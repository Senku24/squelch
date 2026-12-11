package ws

// Live fan-out (WP8 "API pushes highlight", WP10 events, WP11 follow): captions, highlights,
// feed status, events and follow updates from the event topics to WebSocket subscribers, with
// the tier rules of contracts/websocket.md and shedding (captions first, then positions; audio
// never depends on any of this).

import (
	"container/heap"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/prometheus/client_golang/prometheus"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/api/internal/positions"
	"github.com/squelch/squelch/services/api/internal/store"
)

// Optional store capabilities (type-asserted so test fakes need not implement them).

// FeedInfoStore gives a subscribed feed's airport and current state.
type FeedInfoStore interface {
	FeedInfo(ctx context.Context, feedID string) (store.FeedInfo, error)
}

// LiveFeedStore re-checks legal status for the kill switch.
type LiveFeedStore interface {
	LiveFeedIDs(ctx context.Context, ids []string) (map[string]bool, error)
}

// FlagStore lets an admin force shedding with flag ws_shed_level (0, 1 captions, 2 + positions).
type FlagStore interface {
	Flags(ctx context.Context) (map[string]any, error)
}

// FollowService is the AutoSwitch engine as the gateway sees it.
type FollowService interface {
	Current(ctx context.Context, icao24 string) (*contracts.FollowState, error)
	Touch(ctx context.Context, icao24 ...string)
}

// FreeFollowGate meters the free follow allowance (follow.FreeGate).
type FreeFollowGate interface {
	Remaining(ctx context.Context, userID, icao24 string) (time.Duration, error)
}

// Listeners aggregates feed listener counts across replicas (RedisListeners); nil: local only.
type Listeners interface {
	Report(ctx context.Context, counts map[string]int) error
	Totals(ctx context.Context, feeds []string) (map[string]int, error)
}

// Upgrade copy (paywall context lines, docs/BUSINESS_LOGIC.md §6: outcome first, no urgency).
const (
	CaptionsUpgrade = "Premium shows every word as it is spoken, live."
	FollowUpgrade   = "Premium keeps following this flight across every frequency."
)

// Highlight hold: a halo stays this long after the transmission's own duration is unknown.
const (
	minHold        = 2 * time.Second
	maxHold        = 15 * time.Second
	txCacheEntries = 20000
	maxFollows     = 3
)

var (
	mListeners = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "listeners_concurrent",
		Help: "WebSocket feed subscriptions on this replica (listeners proxy) by feed."}, []string{"feed"})
	mShed     = prometheus.NewGauge(prometheus.GaugeOpts{Name: "ws_shed_level", Help: "0 none, 1 captions shed, 2 captions shed and positions thinned."})
	mLiveIn   = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "ws_live_inbound_total", Help: "Topic messages offered to the fan-out by kind and result."}, []string{"kind", "result"})
	mFollows  = prometheus.NewGauge(prometheus.GaugeOpts{Name: "ws_follows", Help: "Active WebSocket follows on this replica."})
	mFeedKill = prometheus.NewCounter(prometheus.CounterOpts{Name: "ws_feed_kill_drops_total", Help: "Feed subscriptions dropped because the feed is no longer live."})
)

func liveMetrics() []prometheus.Collector {
	return []prometheus.Collector{mListeners, mShed, mLiveIn, mFollows, mFeedKill}
}

// ---- subscription index

type subRef struct {
	c           *conn
	s           *sub
	upgradeSent bool // dispatcher goroutine only
}

type followRef struct {
	deadline time.Time // zero: premium (no limit)
}

type liveIndex struct {
	mu       sync.RWMutex
	feeds    map[string]map[*sub]*subRef
	airports map[string]map[*conn]int
	follows  map[string]map[*conn]struct{}
}

func newLiveIndex() *liveIndex {
	return &liveIndex{feeds: map[string]map[*sub]*subRef{}, airports: map[string]map[*conn]int{}, follows: map[string]map[*conn]struct{}{}}
}

func (x *liveIndex) addSub(c *conn, s *sub) {
	if s.channel != "feed" {
		return
	}
	x.mu.Lock()
	m := x.feeds[s.feedID]
	if m == nil {
		m = map[*sub]*subRef{}
		x.feeds[s.feedID] = m
	}
	m[s] = &subRef{c: c, s: s}
	n := len(m)
	if s.airport != "" {
		a := x.airports[s.airport]
		if a == nil {
			a = map[*conn]int{}
			x.airports[s.airport] = a
		}
		a[c]++
	}
	x.mu.Unlock()
	mListeners.WithLabelValues(s.feedID).Set(float64(n))
}

func (x *liveIndex) removeSub(c *conn, s *sub) {
	if s.channel != "feed" {
		return
	}
	x.mu.Lock()
	m := x.feeds[s.feedID]
	delete(m, s)
	n := len(m)
	if n == 0 {
		delete(x.feeds, s.feedID)
	}
	if a := x.airports[s.airport]; a != nil {
		if a[c]--; a[c] <= 0 {
			delete(a, c)
		}
		if len(a) == 0 {
			delete(x.airports, s.airport)
		}
	}
	x.mu.Unlock()
	if n == 0 {
		mListeners.DeleteLabelValues(s.feedID)
	} else {
		mListeners.WithLabelValues(s.feedID).Set(float64(n))
	}
}

func (x *liveIndex) setFollow(c *conn, icao string, on bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	m := x.follows[icao]
	if on {
		if m == nil {
			m = map[*conn]struct{}{}
			x.follows[icao] = m
		}
		m[c] = struct{}{}
	} else if m != nil {
		delete(m, c)
		if len(m) == 0 {
			delete(x.follows, icao)
		}
	}
	n := 0
	for _, v := range x.follows {
		n += len(v)
	}
	mFollows.Set(float64(n))
}

func (x *liveIndex) count(feedID string) int {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return len(x.feeds[feedID])
}

func (x *liveIndex) localCounts() map[string]int {
	x.mu.RLock()
	defer x.mu.RUnlock()
	out := make(map[string]int, len(x.feeds))
	for f, m := range x.feeds {
		out[f] = len(m)
	}
	return out
}

func (x *liveIndex) followed() []string {
	x.mu.RLock()
	defer x.mu.RUnlock()
	out := make([]string, 0, len(x.follows))
	for k := range x.follows {
		out = append(out, k)
	}
	return out
}

// ---- inbound messages

type liveKind int

const (
	kTx liveKind = iota
	kPartial
	kFinal
	kAttr
	kHealth
	kEvent
	kFollow
)

var kindNames = map[liveKind]string{kTx: "transmission", kPartial: "caption_partial", kFinal: "caption", kAttr: "highlight", kHealth: "feed_status", kEvent: "event", kFollow: "follow"}

type liveMsg struct {
	kind liveKind
	v    any
}

type txInfo struct {
	feedID     string
	start, end time.Time
	role       string
	bestRank   int
	final      bool
}

type delayed struct {
	due time.Time
	fn  func(now time.Time)
}

type delayHeap []delayed

func (h delayHeap) Len() int           { return len(h) }
func (h delayHeap) Less(i, j int) bool { return h[i].due.Before(h[j].due) }
func (h delayHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *delayHeap) Push(x any)        { *h = append(*h, x.(delayed)) }
func (h *delayHeap) Pop() any {
	old := *h
	n := len(old)
	x := old[n-1]
	*h = old[:n-1]
	return x
}

type liveState struct {
	idx    *liveIndex
	in     chan liveMsg
	shed   atomic.Int32
	totals atomic.Pointer[map[string]int]

	// dispatcher goroutine only
	txs     map[string]*txInfo
	txOrder []string
	delays  delayHeap
}

func newLiveState() *liveState {
	l := &liveState{idx: newLiveIndex(), in: make(chan liveMsg, 4096), txs: map[string]*txInfo{}}
	empty := map[string]int{}
	l.totals.Store(&empty)
	return l
}

func (h *Hub) offer(k liveKind, v any, droppable bool) {
	m := liveMsg{kind: k, v: v}
	if droppable {
		select {
		case h.live.in <- m:
			mLiveIn.WithLabelValues(kindNames[k], "ok").Inc()
		default:
			mLiveIn.WithLabelValues(kindNames[k], "shed").Inc()
		}
		return
	}
	t := time.NewTimer(time.Second)
	defer t.Stop()
	select {
	case h.live.in <- m:
		mLiveIn.WithLabelValues(kindNames[k], "ok").Inc()
	case <-t.C:
		mLiveIn.WithLabelValues(kindNames[k], "dropped").Inc()
	}
}

// TxClosed records a transmission's span (caption start_ts, highlight hold).
func (h *Hub) TxClosed(m contracts.TopicTransmissionClosed) { h.offer(kTx, m, false) }

// CaptionPartial fans out a streaming caption (final=false). Shed first under load.
func (h *Hub) CaptionPartial(m contracts.TopicTranscriptPartial) { h.offer(kPartial, m, true) }

// Caption fans out a final transcript (final=true).
func (h *Hub) Caption(m contracts.TopicTranscript) { h.offer(kFinal, m, true) }

// Highlight fans out an attribution as a highlight.
func (h *Hub) Highlight(m contracts.TopicAttribution) { h.offer(kAttr, m, false) }

// FeedHealth fans out feed_status.
func (h *Hub) FeedHealth(m contracts.TopicFeedHealth) { h.offer(kHealth, m, false) }

// Event fans out a published event to subscribers of its airport.
func (h *Hub) Event(m contracts.TopicEventConfirmed) { h.offer(kEvent, m, false) }

// Follow fans out a follow state to connections following the aircraft.
func (h *Hub) Follow(m contracts.TopicFollowChange) { h.offer(kFollow, m, false) }

// ---- dispatcher

// RunLive dispatches topic messages until ctx ends. One goroutine owns delivery order.
func (h *Hub) RunLive(ctx context.Context) {
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	report := time.NewTicker(10 * time.Second)
	defer report.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-h.live.in:
			h.dispatch(h.cfg.Now(), m)
		case now := <-t.C:
			h.runDelayed(now)
		case <-report.C:
			go h.reportListeners(ctx)
		}
	}
}

func (h *Hub) runDelayed(now time.Time) {
	for h.live.delays.Len() > 0 && !h.live.delays[0].due.After(now) {
		d := heap.Pop(&h.live.delays).(delayed)
		d.fn(now)
	}
}

func (h *Hub) schedule(due time.Time, fn func(now time.Time)) {
	heap.Push(&h.live.delays, delayed{due: due, fn: fn})
}

func (h *Hub) tx(id string) *txInfo {
	t, ok := h.live.txs[id]
	if !ok {
		t = &txInfo{bestRank: -1 << 30}
		h.live.txs[id] = t
		h.live.txOrder = append(h.live.txOrder, id)
		if len(h.live.txOrder) > txCacheEntries {
			delete(h.live.txs, h.live.txOrder[0])
			h.live.txOrder = h.live.txOrder[1:]
		}
	}
	return t
}

func (h *Hub) dispatch(now time.Time, m liveMsg) {
	switch v := m.v.(type) {
	case contracts.TopicTransmissionClosed:
		t := h.tx(v.TransmissionID)
		t.feedID, t.start, t.end = v.FeedID, v.StartTs, v.EndTs
	case contracts.TopicTranscriptPartial:
		t := h.tx(v.TransmissionID)
		if t.final || h.live.shed.Load() >= 1 {
			return
		}
		h.sendCaption(now, v.TransmissionID, v.FeedID, t, v.Words, false, "", nil, v.ModelVersion)
	case contracts.TopicTranscript:
		t := h.tx(v.TransmissionID)
		if v.Rank < t.bestRank {
			return // a better model's transcript already went out
		}
		t.bestRank, t.final, t.role = v.Rank, true, v.SpeakerRole
		if h.live.shed.Load() >= 1 {
			return
		}
		h.sendCaption(now, v.TransmissionID, v.FeedID, t, v.Words, true, v.SpeakerRole, v.SpeakerLabel, v.ModelVersion)
	case contracts.TopicAttribution:
		h.sendHighlight(now, v)
	case contracts.TopicFeedHealth:
		h.sendFeedStatus(now, v)
	case contracts.TopicEventConfirmed:
		h.sendEvent(now, v)
	case contracts.TopicFollowChange:
		h.sendFollow(now, v)
	}
}

// Wire shapes with millisecond timestamps (contracts/websocket.md).
type captionMsg struct {
	Type           string                 `json:"type"`
	SubID          string                 `json:"sub_id"`
	TransmissionID string                 `json:"transmission_id"`
	FeedID         string                 `json:"feed_id"`
	StartTs        string                 `json:"start_ts"`
	Words          []contracts.WordTiming `json:"words"`
	Final          bool                   `json:"final"`
	SpeakerRole    string                 `json:"speaker_role,omitempty"`
	SpeakerLabel   *string                `json:"speaker_label,omitempty"`
	ModelVersion   string                 `json:"model_version,omitempty"`
}

type feedStatusMsg struct {
	Type        string  `json:"type"`
	FeedID      string  `json:"feed_id"`
	State       string  `json:"state"`
	Listeners   int     `json:"listeners"`
	LastHeardAt *string `json:"last_heard_at,omitempty"`
}

func fmtTime(t time.Time) string { return t.UTC().Format(TimeLayout) }

func (h *Hub) sendCaption(now time.Time, txID, feedID string, t *txInfo, words []contracts.WordTiming, final bool, role string, label *string, model string) {
	start := t.start
	if start.IsZero() {
		start = now
		if n := len(words); n > 0 {
			start = now.Add(-time.Duration(words[n-1].T1Ms) * time.Millisecond)
		}
	}
	if words == nil {
		words = []contracts.WordTiming{}
	}
	if role != "atc" && role != "pilot" && role != "unknown" {
		role = ""
	}
	base := captionMsg{Type: "caption", TransmissionID: txID, FeedID: feedID, StartTs: fmtTime(start), Words: words, Final: final,
		SpeakerRole: role, SpeakerLabel: label, ModelVersion: model}
	upgrade, _ := json.Marshal(contracts.WsUpgradeRequired{Type: "upgrade_required", Feature: "captions", Context: CaptionsUpgrade})
	idx := h.live.idx
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	for _, r := range idx.feeds[feedID] {
		if !r.s.premium {
			// Free: no captions, live or delayed (OPEN_QUESTIONS 3 and 4); one upgrade prompt per subscription.
			if !r.upgradeSent {
				r.upgradeSent = true
				r.c.enqueueLive(now, frame{"upgrade_required", upgrade}, false)
			}
			continue
		}
		m := base
		m.SubID = r.s.id
		b, err := json.Marshal(m)
		if err != nil {
			continue
		}
		r.c.enqueueLive(now, frame{"caption", b}, true)
	}
}

func (h *Hub) sendHighlight(now time.Time, a contracts.TopicAttribution) {
	icao := a.Icao24
	if icao != nil {
		v := strings.ToLower(*icao)
		// Never anchor to a blocked or malformed aircraft: no anchor rather than a wrong one.
		if !positions.ValidICAO(v) || h.pos.Blocked(v) {
			icao = nil
		} else {
			icao = &v
		}
	}
	score := a.Score
	if score < 0 || score > 1 || score != score {
		score = 0
	}
	t := h.tx(a.TransmissionID)
	state := "addressed"
	if t.role == "pilot" {
		state = "transmitting"
	}
	hold := minHold
	if !t.start.IsZero() && t.end.After(t.start) {
		hold = min(max(t.end.Sub(t.start), minHold), maxHold)
	}
	build := func(st string) func(subID string) []byte {
		return func(subID string) []byte {
			sid := subID
			b, _ := json.Marshal(contracts.WsHighlight{Type: "highlight", SubID: &sid, TransmissionID: a.TransmissionID, FeedID: a.FeedID,
				Icao24: icao, Score: score, State: st})
			return b
		}
	}
	h.deliverDelayed(now, a.FeedID, build(state), 0)
	if icao != nil {
		h.schedule(now.Add(hold), func(n time.Time) { h.deliverDelayed(n, a.FeedID, build("ended"), 0) })
	}
}

// deliverDelayed sends to real-time subscriptions of the feed now and schedules the same
// message for each delayed subscription class (free: 60 s unless home feed). With only > 0 it
// delivers just to subscriptions with that delay (a scheduled release).
func (h *Hub) deliverDelayed(now time.Time, feedID string, build func(subID string) []byte, only time.Duration) {
	idx := h.live.idx
	idx.mu.RLock()
	later := map[time.Duration]bool{}
	for _, r := range idx.feeds[feedID] {
		switch {
		case only > 0 && r.s.delay == only, only == 0 && r.s.delay == 0:
			r.c.enqueueLive(now, frame{"highlight", build(r.s.id)}, false)
		case only == 0 && r.s.delay > 0:
			later[r.s.delay] = true
		}
	}
	idx.mu.RUnlock()
	for d := range later {
		h.schedule(now.Add(d), func(n time.Time) { h.deliverDelayed(n, feedID, build, d) })
	}
}

func (h *Hub) listenersFor(feedID string, local int) int {
	if t := *h.live.totals.Load(); t != nil {
		if n, ok := t[feedID]; ok && n >= local {
			return n
		}
	}
	return local
}

func (h *Hub) sendFeedStatus(now time.Time, m contracts.TopicFeedHealth) {
	switch m.State {
	case "live", "degraded", "offline":
	default:
		return
	}
	idx := h.live.idx
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	refs := idx.feeds[m.FeedID]
	msg := feedStatusMsg{Type: "feed_status", FeedID: m.FeedID, State: m.State, Listeners: h.listenersFor(m.FeedID, len(refs))}
	if !m.LastPacketAt.IsZero() {
		s := fmtTime(m.LastPacketAt)
		msg.LastHeardAt = &s
	}
	b, err := json.Marshal(msg)
	if err != nil {
		return
	}
	sent := map[*conn]bool{}
	for _, r := range refs {
		if !sent[r.c] {
			sent[r.c] = true
			r.c.enqueueLive(now, frame{"feed_status", b}, false)
		}
	}
}

func (h *Hub) sendEvent(now time.Time, e contracts.Event) {
	if e.Status == nil || *e.Status != "published" {
		return
	}
	if e.Icao24 != nil && h.pos.Blocked(strings.ToLower(*e.Icao24)) {
		e.Icao24 = nil
	}
	b, err := json.Marshal(contracts.WsEvent{Type: "event", Event: e})
	if err != nil {
		return
	}
	idx := h.live.idx
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	sent := map[*conn]bool{}
	if e.AirportIcao != nil {
		for c := range idx.airports[*e.AirportIcao] {
			sent[c] = true
			c.enqueueLive(now, frame{"event", b}, false)
		}
	}
	if e.FeedId != nil {
		for _, r := range idx.feeds[e.FeedId.String()] {
			if !sent[r.c] {
				sent[r.c] = true
				r.c.enqueueLive(now, frame{"event", b}, false)
			}
		}
	}
}

// FollowMessage converts a FollowState to the WebSocket follow message.
func FollowMessage(s contracts.FollowState) contracts.WsFollow {
	m := contracts.WsFollow{Type: "follow", Icao24: s.Icao24, State: string(s.State), FromLabel: s.FromLabel, ToLabel: s.ToLabel, EtaSeconds: s.EtaSeconds}
	if s.FeedId != nil {
		v := s.FeedId.String()
		m.FeedID = &v
	}
	if s.NextFeedId != nil {
		v := s.NextFeedId.String()
		m.NextFeedID = &v
	}
	if s.Reason != nil {
		v := string(*s.Reason)
		m.Reason = &v
	}
	if s.Confidence != nil {
		v := float64(*s.Confidence)
		m.Confidence = &v
	}
	return m
}

func (h *Hub) sendFollow(now time.Time, s contracts.FollowState) {
	icao := strings.ToLower(s.Icao24)
	if h.pos.Blocked(icao) {
		return
	}
	b, err := json.Marshal(FollowMessage(s))
	if err != nil {
		return
	}
	idx := h.live.idx
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	for c := range idx.follows[icao] {
		c.enqueueLive(now, frame{"follow", b}, false)
	}
}

// enqueueLive queues a live frame without blocking (dispatcher goroutine only). Droppable
// frames (captions) are shed once the queue is half full; a queue full for longer than
// SlowClose closes the connection.
func (c *conn) enqueueLive(now time.Time, f frame, droppable bool) {
	if c.ctx.Err() != nil {
		return
	}
	if droppable && len(c.live) >= cap(c.live)/2 {
		mDropped.WithLabelValues(f.typ).Inc()
		return
	}
	select {
	case c.live <- f:
		c.liveFullSince = time.Time{}
		return
	default:
	}
	mDropped.WithLabelValues(f.typ).Inc()
	if c.liveFullSince.IsZero() {
		c.liveFullSince = now
	} else if now.Sub(c.liveFullSince) > c.h.cfg.SlowClose {
		mSlow.Inc()
		c.log.Warn("closing slow client (live queue)", "full_for_ms", now.Sub(c.liveFullSince).Milliseconds())
		c.close(websocket.StatusPolicyViolation, "slow consumer")
	}
}

// ---- listeners, kill switch, shedding, follows (background)

func (h *Hub) reportListeners(ctx context.Context) {
	if h.cfg.Listeners == nil {
		return
	}
	counts := h.live.idx.localCounts()
	c, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := h.cfg.Listeners.Report(c, counts); err != nil {
		h.log.Debug("listener report failed", "err", err)
		return
	}
	feeds := make([]string, 0, len(counts))
	for f := range counts {
		feeds = append(feeds, f)
	}
	if t, err := h.cfg.Listeners.Totals(c, feeds); err == nil {
		h.live.totals.Store(&t)
	}
}

// RunMaintenance re-checks legal status of subscribed feeds (kill switch: subscriptions to a
// feed that is no longer live are dropped within FeedCheck), re-reads the shed flag and
// heartbeats followed aircraft to the AutoSwitch leader.
func (h *Hub) RunMaintenance(ctx context.Context) {
	t := time.NewTicker(h.cfg.FeedCheck)
	defer t.Stop()
	beat := time.NewTicker(10 * time.Second)
	defer beat.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-beat.C:
			if h.cfg.Follow != nil {
				if list := h.live.idx.followed(); len(list) > 0 {
					c, cancel := context.WithTimeout(ctx, 2*time.Second)
					h.cfg.Follow.Touch(c, list...)
					cancel()
				}
			}
		case <-t.C:
			h.checkFeeds(ctx)
			h.readShedFlag(ctx)
		}
	}
}

func (h *Hub) checkFeeds(ctx context.Context) {
	ls, ok := h.st.(LiveFeedStore)
	if !ok {
		return
	}
	counts := h.live.idx.localCounts()
	if len(counts) == 0 {
		return
	}
	ids := make([]string, 0, len(counts))
	for f := range counts {
		ids = append(ids, f)
	}
	c, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	live, err := ls.LiveFeedIDs(c, ids)
	if err != nil {
		return // keep serving: a database blip must not drop listeners
	}
	for _, id := range ids {
		if !live[id] {
			h.dropFeed(id)
		}
	}
}

// dropFeed removes every subscription to a feed that was taken off air.
func (h *Hub) dropFeed(feedID string) {
	idx := h.live.idx
	idx.mu.RLock()
	refs := make([]*subRef, 0, len(idx.feeds[feedID]))
	for _, r := range idx.feeds[feedID] {
		refs = append(refs, r)
	}
	idx.mu.RUnlock()
	for _, r := range refs {
		mFeedKill.Inc()
		r.c.sendError(CodeInvalidMessage, "this feed has been taken off air")
		r.c.mu.Lock()
		_, ok := r.c.subs[r.s.id]
		delete(r.c.subs, r.s.id)
		r.c.mu.Unlock()
		if ok {
			mSubs.WithLabelValues(r.s.channel).Dec()
			idx.removeSub(r.c, r.s)
		}
	}
	if len(refs) > 0 {
		h.log.Info("feed taken off air: subscriptions dropped", "feed_id", feedID, "subscriptions", len(refs))
	}
}

func (h *Hub) readShedFlag(ctx context.Context) {
	fs, ok := h.st.(FlagStore)
	if !ok {
		return
	}
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	flags, err := fs.Flags(c)
	if err != nil {
		return
	}
	lvl := int32(0)
	if v, ok := flags["ws_shed_level"].(float64); ok && v >= 0 && v <= 2 {
		lvl = int32(v)
	}
	h.flagShed.Store(lvl)
}

// updateShed computes the shed level from connection count and the admin flag (tick goroutine).
func (h *Hub) updateShed(conns int) int32 {
	lvl := h.flagShed.Load()
	if n := h.cfg.ShedPositionsConns; n > 0 && conns > n {
		lvl = max(lvl, 2)
	} else if n := h.cfg.ShedCaptionsConns; n > 0 && conns > n {
		lvl = max(lvl, 1)
	}
	if h.live.shed.Swap(lvl) != lvl {
		mShed.Set(float64(lvl))
		h.log.Warn("shed level changed", "level", lvl, "connections", conns)
	}
	return lvl
}

// expireFollows ends free follows past their allowance (tick goroutine).
func (h *Hub) expireFollows(now time.Time, conns []*conn) {
	for _, c := range conns {
		var expired []string
		c.mu.Lock()
		for icao, f := range c.follows {
			if !f.deadline.IsZero() && now.After(f.deadline) {
				expired = append(expired, icao)
				delete(c.follows, icao)
			}
		}
		c.mu.Unlock()
		for _, icao := range expired {
			h.live.idx.setFollow(c, icao, false)
			c.sendCtrl("upgrade_required", contracts.WsUpgradeRequired{Type: "upgrade_required", Feature: "follow", Context: FollowUpgrade})
		}
	}
}

// ---- connection side

func (c *conn) follow(icao string) {
	icao = strings.ToLower(strings.TrimSpace(icao))
	if !positions.ValidICAO(icao) {
		c.sendError(CodeInvalidMessage, "icao24 must be 6 lowercase hex digits")
		return
	}
	svc := c.h.cfg.Follow
	if svc == nil {
		c.sendError(CodeUnsupportedChannel, "follow is not available right now")
		return
	}
	if c.h.pos.Blocked(icao) {
		c.sendError(CodeInvalidMessage, "no such aircraft")
		return
	}
	c.mu.Lock()
	_, already := c.follows[icao]
	n := len(c.follows)
	c.mu.Unlock()
	if !already && n >= maxFollows {
		c.sendError(CodeTooManySubscriptions, "at most 3 follows per connection")
		return
	}
	ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
	defer cancel()
	v, err := c.viewer(ctx)
	if err != nil {
		c.unavailable(err)
		return
	}
	ref := followRef{}
	if !v.Premium {
		left := time.Duration(0)
		if g := c.h.cfg.FreeFollow; g != nil {
			if left, err = g.Remaining(ctx, c.userID, icao); err != nil {
				c.unavailable(err)
				return
			}
		}
		if left <= 0 {
			c.sendCtrl("upgrade_required", contracts.WsUpgradeRequired{Type: "upgrade_required", Feature: "follow", Context: FollowUpgrade})
			return
		}
		ref.deadline = c.h.cfg.Now().Add(left)
	}
	c.mu.Lock()
	c.follows[icao] = ref
	c.mu.Unlock()
	c.h.live.idx.setFollow(c, icao, true)
	svc.Touch(ctx, icao)
	s, err := svc.Current(ctx, icao)
	if err != nil {
		c.log.Warn("follow state unavailable", "err", err)
		return
	}
	if s != nil {
		c.sendCtrl("follow", FollowMessage(*s))
	}
}

func (c *conn) unfollow(icao string) {
	icao = strings.ToLower(strings.TrimSpace(icao))
	c.mu.Lock()
	_, ok := c.follows[icao]
	delete(c.follows, icao)
	c.mu.Unlock()
	if ok {
		c.h.live.idx.setFollow(c, icao, false)
	}
}

func (c *conn) dropFollows() {
	c.mu.Lock()
	list := make([]string, 0, len(c.follows))
	for k := range c.follows {
		list = append(list, k)
	}
	c.follows = map[string]followRef{}
	c.mu.Unlock()
	for _, k := range list {
		c.h.live.idx.setFollow(c, k, false)
	}
}

// feedSnapshot fills the sub's airport and sends the feed's current status (subscribe time).
func (c *conn) feedSnapshot(ctx context.Context, s *sub) *feedStatusMsg {
	fi, ok := c.h.st.(FeedInfoStore)
	if !ok {
		return nil
	}
	info, err := fi.FeedInfo(ctx, s.feedID)
	if err != nil {
		return nil
	}
	s.airport = info.AirportICAO
	m := &feedStatusMsg{Type: "feed_status", FeedID: s.feedID, State: info.State}
	if info.LastPacketAt != nil {
		v := fmtTime(*info.LastPacketAt)
		m.LastHeardAt = &v
	}
	return m
}

package follow

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	contracts "github.com/squelch/squelch/packages/contracts/go"
)

// Follow states and reasons (contracts FollowState).
const (
	StateTuned  = "tuned"
	StateGap    = "gap"
	StateLanded = "landed"
	StateLost   = "lost"

	ReasonHandoff   = "handoff_heard"
	ReasonPredicted = "predicted"
	ReasonElsewhere = "heard_elsewhere"
)

var (
	mSwitches = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "follow_switches_total",
		Help: "AutoSwitch feed changes by reason."}, []string{"reason"})
	mStates = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "follow_state_changes_total",
		Help: "Follow state messages published by state."}, []string{"state"})
	mTracks = prometheus.NewGauge(prometheus.GaugeOpts{Name: "follow_tracks", Help: "Aircraft the AutoSwitch leader evaluates."})
	mLeader = prometheus.NewGauge(prometheus.GaugeOpts{Name: "follow_leader", Help: "1 when this replica holds the AutoSwitch lease."})
	mLoad   = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "follow_facility_loads_total",
		Help: "Facility index reloads by result."}, []string{"result"})
)

// Metrics returns the package collectors.
func Metrics() []prometheus.Collector {
	return []prometheus.Collector{mSwitches, mStates, mTracks, mLeader, mLoad}
}

// Config tunes the engine (config.Extra FOLLOW_*).
type Config struct {
	Grace         time.Duration // 2 s after the last transmission on the current feed
	Hysteresis    int           // 3 consecutive position updates
	SpeechLock    time.Duration // 5 min: predictions cannot undo a heard handoff
	HandoffWindow time.Duration // 30 s: "heard elsewhere" after a handoff
	LostAfter     time.Duration // 60 s without a position
	ActiveFor     time.Duration // 60 s: an aircraft stays evaluated this long after its last follower ping
	Tick          time.Duration // 100 ms
	Now           func() time.Time
}

func (c *Config) defaults() {
	if c.Grace <= 0 {
		c.Grace = 2 * time.Second
	}
	if c.Hysteresis < 1 {
		c.Hysteresis = 3
	}
	if c.SpeechLock <= 0 {
		c.SpeechLock = 5 * time.Minute
	}
	if c.HandoffWindow <= 0 {
		c.HandoffWindow = 30 * time.Second
	}
	if c.LostAfter <= 0 {
		c.LostAfter = 60 * time.Second
	}
	if c.ActiveFor <= 0 {
		c.ActiveFor = 60 * time.Second
	}
	if c.Tick <= 0 {
		c.Tick = 100 * time.Millisecond
	}
	if c.Now == nil {
		c.Now = time.Now
	}
}

// Sink receives every published state (Kafka follow.changes, or the local hub without Kafka).
type Sink func(ctx context.Context, s contracts.FollowState) error

// TxSpan is a closed transmission.
type TxSpan struct {
	FeedID     string
	Start, End time.Time
}

type pending struct {
	dec    Decision
	reason string
	conf   float64
	due    time.Time
}

type track struct {
	icao       string
	cur        *Decision
	state      string
	last       *contracts.FollowState
	candKey    string
	candCount  int
	lastPosTs  time.Time
	lockUntil  time.Time
	handoffTil time.Time
	pending    *pending
	airborne   bool
	lastEta    int
}

// Engine is the AutoSwitch state machine. Positions and transmissions are fed on every
// replica (cheap); only the lease holder evaluates and publishes.
type Engine struct {
	cfg     Config
	idx     atomic.Pointer[Index]
	leader  interface{ IsLeader() bool }
	active  ActiveSet
	states  States
	sink    Sink
	blocked func(string) bool
	log     *slog.Logger

	mu      sync.Mutex
	pos     map[string]Position
	tracks  map[string]*track
	txs     map[string]TxSpan
	txOrder []string
	lastEnd map[string]time.Time // feed -> end of the last closed transmission
}

// NewEngine returns an engine. leader may be nil (always leader), blocked may be nil.
func NewEngine(cfg Config, leader interface{ IsLeader() bool }, active ActiveSet, states States, sink Sink, blocked func(string) bool, log *slog.Logger) *Engine {
	cfg.defaults()
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if blocked == nil {
		blocked = func(string) bool { return false }
	}
	e := &Engine{cfg: cfg, leader: leader, active: active, states: states, sink: sink, blocked: blocked,
		log: log.With("component", "follow"), pos: map[string]Position{}, tracks: map[string]*track{},
		txs: map[string]TxSpan{}, lastEnd: map[string]time.Time{}}
	e.idx.Store(&Index{byID: map[string]*Facility{}, feeds: map[string]*Feed{}, byFac: map[string][]*Feed{}})
	return e
}

// SetIndex swaps the facility index (periodic reload; kill switch removes feeds).
func (e *Engine) SetIndex(x *Index) { e.idx.Store(x) }

// Index returns the current facility index.
func (e *Engine) Index() *Index { return e.idx.Load() }

func (e *Engine) isLeader() bool { return e.leader == nil || e.leader.IsLeader() }

// Position records the latest fused position (every replica).
func (e *Engine) Position(m contracts.TopicPositionFused) {
	icao := strings.ToLower(m.Icao24)
	if e.blocked(icao) {
		return
	}
	p := Position{Icao24: icao, Ts: m.Ts, Lat: m.Lat, Lon: m.Lon, OnGround: m.OnGround, Phase: m.Phase}
	if m.AltFt != nil {
		p.AltFt, p.HasAlt = *m.AltFt, true
	}
	if m.GsKt != nil {
		p.GsKt = *m.GsKt
	}
	if m.TrackDeg != nil {
		p.TrackDeg, p.HasTrack = *m.TrackDeg, true
	}
	if m.VrateFpm != nil {
		p.VrateFpm = *m.VrateFpm
	}
	if m.Callsign != nil {
		p.Callsign = NormalizeCallsign(*m.Callsign)
	}
	e.mu.Lock()
	if old, ok := e.pos[icao]; !ok || !p.Ts.Before(old.Ts) {
		e.pos[icao] = p
	}
	e.mu.Unlock()
}

const txCacheSize = 20000

// TxClosed records a closed transmission: its end time gates switches on that feed.
func (e *Engine) TxClosed(m contracts.TopicTransmissionClosed) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.txs[m.TransmissionID]; !ok {
		e.txOrder = append(e.txOrder, m.TransmissionID)
		if len(e.txOrder) > txCacheSize {
			delete(e.txs, e.txOrder[0])
			e.txOrder = e.txOrder[1:]
		}
	}
	e.txs[m.TransmissionID] = TxSpan{FeedID: m.FeedID, Start: m.StartTs, End: m.EndTs}
	if m.Source == "live" && m.EndTs.After(e.lastEnd[m.FeedID]) {
		e.lastEnd[m.FeedID] = m.EndTs
	}
}

// Transcript applies speech confirmation (§2.2) for followed aircraft named in it.
func (e *Engine) Transcript(m contracts.TopicTranscript) {
	if !e.isLeader() || len(m.Callsigns) == 0 {
		return
	}
	now := e.cfg.Now()
	idx := e.Index()
	named := map[string]bool{}
	for _, c := range m.Callsigns {
		named[NormalizeCallsign(c)] = true
	}
	h := ParseHandoff(m.Text)
	e.mu.Lock()
	defer e.mu.Unlock()
	instrEnd := now
	if tx, ok := e.txs[m.TransmissionID]; ok && !tx.End.IsZero() {
		instrEnd = tx.End
	}
	for _, t := range e.tracks {
		p, ok := e.pos[t.icao]
		if !ok || p.Callsign == "" || !named[p.Callsign] {
			continue
		}
		curFeed := ""
		var from *Facility
		if t.cur != nil {
			from = t.cur.Facility
			if t.cur.Feed != nil {
				curFeed = t.cur.Feed.ID
			}
		}
		addressedHere := m.FeedID == curFeed || curFeed == ""
		switch {
		case h.Found && addressedHere && m.SpeakerRole != "pilot":
			dec, ok := idx.ResolveHandoff(h, p, from)
			if !ok {
				t.handoffTil = now.Add(e.cfg.HandoffWindow)
				continue
			}
			if t.cur != nil && dec.Key() == t.cur.Key() {
				continue
			}
			t.pending = &pending{dec: dec, reason: ReasonHandoff, conf: 0.95, due: instrEnd.Add(e.cfg.Grace)}
			t.lockUntil = now.Add(e.cfg.SpeechLock)
			if dec.Feed == nil {
				t.handoffTil = now.Add(e.cfg.HandoffWindow)
			}
			e.log.Info("handoff heard", "icao24", t.icao, "to", dec.Label, "transmission_id", m.TransmissionID)
		case h.FrequencyChange && addressedHere:
			t.handoffTil = now.Add(e.cfg.HandoffWindow)
		case m.FeedID != curFeed && (now.Before(t.handoffTil) || t.state == StateGap):
			fd := idx.Feed(m.FeedID)
			if fd == nil {
				continue
			}
			dec := Decision{Facility: idx.Facility(fd.FacilityID), Role: fd.Kind, Feed: fd, Covered: true, Label: fd.Label, FreqKHz: fd.KHz}
			t.pending = &pending{dec: dec, reason: ReasonElsewhere, conf: 0.85, due: now}
			t.lockUntil = now.Add(e.cfg.SpeechLock)
			t.handoffTil = time.Time{}
		}
	}
}

// Run evaluates followed aircraft every tick while this replica holds the lease.
func (e *Engine) Run(ctx context.Context) {
	t := time.NewTicker(e.cfg.Tick)
	defer t.Stop()
	var lastActive time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now := e.cfg.Now()
		if !e.isLeader() {
			e.mu.Lock()
			e.tracks = map[string]*track{}
			e.mu.Unlock()
			mTracks.Set(0)
			continue
		}
		if now.Sub(lastActive) >= time.Second && e.active != nil {
			lastActive = now
			c, cancel := context.WithTimeout(ctx, time.Second)
			list, err := e.active.List(c, now.Add(-e.cfg.ActiveFor))
			cancel()
			if err == nil {
				e.syncTracks(list)
			}
		}
		for _, s := range e.Step(now) {
			e.publish(ctx, s)
		}
		e.prune(now)
	}
}

func (e *Engine) syncTracks(list []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	want := map[string]bool{}
	for _, i := range list {
		if e.blocked(i) {
			continue
		}
		want[i] = true
		if _, ok := e.tracks[i]; !ok {
			e.tracks[i] = &track{icao: i}
		}
	}
	for i := range e.tracks {
		if !want[i] {
			delete(e.tracks, i)
		}
	}
	mTracks.Set(float64(len(e.tracks)))
}

// Track starts evaluating an aircraft on this replica right away (tests, single replica).
func (e *Engine) Track(icao string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.tracks[icao]; !ok {
		e.tracks[icao] = &track{icao: icao}
	}
}

func (e *Engine) prune(now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for k, p := range e.pos {
		if now.Sub(p.Ts) > 10*time.Minute {
			delete(e.pos, k)
		}
	}
}

// Step advances every track to now and returns the states to publish.
func (e *Engine) Step(now time.Time) []contracts.FollowState {
	idx := e.Index()
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []contracts.FollowState
	for _, t := range e.tracks {
		if s := e.stepTrack(t, idx, now); s != nil {
			out = append(out, *s)
		}
	}
	return out
}

func (e *Engine) stepTrack(t *track, idx *Index, now time.Time) *contracts.FollowState {
	if e.blocked(t.icao) {
		return nil
	}
	p, ok := e.pos[t.icao]
	if !ok || now.Sub(p.Ts) > e.cfg.LostAfter {
		if t.state == StateLost || (!ok && t.last == nil) {
			return nil
		}
		t.state, t.pending = StateLost, nil
		return e.emit(t, idx, p, "", 0, nil)
	}
	if !p.OnGround {
		t.airborne = true
	}
	var reason string
	var conf float64
	switched := false
	if p.Ts.After(t.lastPosTs) {
		t.lastPosTs = p.Ts
		dec := idx.Controlling(p)
		if dec.Key() == t.candKey {
			t.candCount++
		} else {
			t.candKey, t.candCount = dec.Key(), 1
		}
		switch {
		case t.cur == nil:
			t.cur, reason, conf, switched = &dec, ReasonPredicted, predictedConfidence(dec), true
		case dec.Key() != t.cur.Key() && t.candCount >= e.cfg.Hysteresis && now.After(t.lockUntil) && t.pending == nil:
			t.pending = &pending{dec: dec, reason: ReasonPredicted, conf: predictedConfidence(dec), due: now}
		}
	}
	var fromLabel *string
	if pd := t.pending; pd != nil && !switched {
		due := pd.due
		if t.cur != nil && t.cur.Feed != nil {
			if end, ok := e.lastEnd[t.cur.Feed.ID]; ok && end.Add(e.cfg.Grace).After(due) {
				due = end.Add(e.cfg.Grace) // never cut a transmission on the current feed
			}
		}
		if !now.Before(due) {
			if t.cur != nil {
				l := t.cur.Label
				fromLabel = &l
			}
			d := pd.dec
			t.cur, reason, conf, switched, t.pending = &d, pd.reason, pd.conf, true, nil
			t.candKey, t.candCount = d.Key(), e.cfg.Hysteresis
		}
	}
	state := StateTuned
	switch {
	case t.cur != nil && t.cur.Feed == nil:
		state = StateGap
	case p.OnGround && t.airborne && p.GsKt < 40:
		state = StateLanded
	}
	if !switched && state == t.state {
		if state == StateGap && t.last != nil { // refresh the ETA when it drifts a minute
			if _, eta, ok := idx.NextCovered(p, t.cur.Key()); ok && absInt(int(eta.Seconds())-t.lastEta) < 60 {
				return nil
			}
		} else {
			return nil
		}
	}
	if switched && reason != "" && t.last != nil {
		mSwitches.WithLabelValues(reason).Inc()
	}
	if reason == "" && t.last != nil && t.last.Reason != nil {
		reason, conf = string(*t.last.Reason), float64(deref32(t.last.Confidence))
	}
	t.state = state
	return e.emit(t, idx, p, reason, conf, fromLabel)
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func deref32(f *float32) float32 {
	if f == nil {
		return 0
	}
	return *f
}

func predictedConfidence(d Decision) float64 {
	switch d.Role {
	case "ground", "tower":
		return 0.8
	case "approach", "departure":
		return 0.7
	}
	return 0.6
}

func (e *Engine) emit(t *track, idx *Index, p Position, reason string, conf float64, fromLabel *string) *contracts.FollowState {
	s := e.state(t, idx, p, reason, conf, fromLabel)
	mStates.WithLabelValues(t.state).Inc()
	return s
}

// state builds the follow state for t and records it as t.last, without counting a state change.
func (e *Engine) state(t *track, idx *Index, p Position, reason string, conf float64, fromLabel *string) *contracts.FollowState {
	s := contracts.FollowState{Icao24: t.icao, State: contracts.FollowStateState(t.state)}
	if reason != "" {
		r := contracts.FollowStateReason(reason)
		s.Reason = &r
		c := float32(conf)
		s.Confidence = &c
	}
	if t.cur != nil {
		if t.cur.Feed != nil {
			id := uuid.MustParse(t.cur.Feed.ID)
			s.FeedId = &id
		}
		l := t.cur.Label
		s.ToLabel = &l
	}
	if fromLabel != nil {
		s.FromLabel = fromLabel
	} else if t.last != nil {
		s.FromLabel = t.last.FromLabel
	}
	if t.state == StateGap && t.cur != nil {
		if next, eta, ok := idx.NextCovered(p, t.cur.Key()); ok {
			id := uuid.MustParse(next.Feed.ID)
			s.NextFeedId = &id
			n := int(eta.Seconds())
			s.EtaSeconds = &n
			t.lastEta = n
		}
	}
	if t.state == StateLost {
		s.Reason, s.Confidence = nil, ptr32(0)
	}
	t.last = &s
	return &s
}

func ptr32(f float32) *float32 { return &f }

func (e *Engine) publish(ctx context.Context, s contracts.FollowState) {
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if e.states != nil {
		if err := e.states.Put(c, s); err != nil {
			e.log.Warn("follow state not stored", "icao24", s.Icao24, "err", err)
		}
	}
	e.mu.Lock()
	sink := e.sink
	e.mu.Unlock()
	if sink != nil {
		if err := sink(c, s); err != nil {
			e.log.Warn("follow change not published", "icao24", s.Icao24, "err", err)
		}
	}
}

// Current returns the stored state, or a one-shot prediction from the latest position
// (no hysteresis) when the leader has not published one yet. nil: no position known.
func (e *Engine) Current(ctx context.Context, icao string) (*contracts.FollowState, error) {
	if e.blocked(icao) {
		return nil, nil
	}
	if e.active != nil {
		_ = e.active.Touch(ctx, icao)
	}
	if e.states != nil {
		s, err := e.states.Get(ctx, icao)
		if err != nil {
			return nil, err
		}
		if s != nil {
			return s, nil
		}
	}
	return e.Predict(icao), nil
}

// Predict computes the controlling feed from the latest position alone.
func (e *Engine) Predict(icao string) *contracts.FollowState {
	now := e.cfg.Now()
	e.mu.Lock()
	p, ok := e.pos[icao]
	e.mu.Unlock()
	if !ok {
		return nil
	}
	t := &track{icao: icao}
	idx := e.Index()
	if now.Sub(p.Ts) > e.cfg.LostAfter {
		t.state = StateLost
		return e.emitQuiet(t, idx, p, "", 0)
	}
	d := idx.Controlling(p)
	t.cur, t.state = &d, StateTuned
	if d.Feed == nil {
		t.state = StateGap
	}
	return e.emitQuiet(t, idx, p, ReasonPredicted, predictedConfidence(d))
}

// emitQuiet builds a predicted state: predictions are not published state changes, so they are
// not counted in follow_state_changes_total.
func (e *Engine) emitQuiet(t *track, idx *Index, p Position, reason string, conf float64) *contracts.FollowState {
	return e.state(t, idx, p, reason, conf, nil)
}

// Touch marks aircraft as followed (WebSocket follow and heartbeat).
func (e *Engine) Touch(ctx context.Context, icaos ...string) {
	if e.active != nil && len(icaos) > 0 {
		_ = e.active.Touch(ctx, icaos...)
	}
}

// Seen reports whether a recent position is known (any replica).
func (e *Engine) Seen(icao string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, ok := e.pos[icao]
	return ok
}

// SetSink replaces the publish sink (set once before Run; the app wires it after the hub).
func (e *Engine) SetSink(s Sink) {
	e.mu.Lock()
	e.sink = s
	e.mu.Unlock()
}

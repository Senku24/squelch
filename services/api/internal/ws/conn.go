package ws

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/api/internal/positions"
	"github.com/squelch/squelch/services/api/internal/store"
)

// TimeLayout is the contract's server timestamp: ISO-8601 UTC with milliseconds.
const TimeLayout = "2006-01-02T15:04:05.000Z07:00"

const ctrlQueue = 16 // control replies (subscribed, error, pong); a full queue means the client is not reading

type frame struct {
	typ string
	b   []byte
}

type closeMsg struct {
	code   websocket.StatusCode
	reason string
}

type sub struct {
	id, channel string
	delay       time.Duration
	bbox        [4]float64
	icao24      string
	feedID      string
	premium     bool   // feed subs: captions allowed
	airport     string // feed subs: the feed's airport (event fan-out)
}

// positionsMsg is contracts.WsPositions with t rendered in TimeLayout (encoding/json would
// drop trailing zero milliseconds).
type positionsMsg struct {
	Type     string                         `json:"type"`
	SubID    string                         `json:"sub_id"`
	T        string                         `json:"t"`
	Aircraft []contracts.WsPositionAircraft `json:"aircraft"`
}

type conn struct {
	h      *Hub
	ws     *websocket.Conn // nil in unit tests
	userID string
	log    *slog.Logger
	ctx    context.Context
	cancel context.CancelFunc
	ctrl   chan frame
	live   chan frame // captions, highlights, feed status, events, follow (live.go)
	data   chan frame

	closeReq chan closeMsg // cap 1

	closeOnce sync.Once
	closeFn   func(code websocket.StatusCode, reason string)

	mu      sync.Mutex
	subs    map[string]*sub
	seq     int
	follows map[string]followRef

	fullSince     time.Time // tick goroutine only
	liveFullSince time.Time // live dispatcher goroutine only
}

func (h *Hub) newConn(userID string, wsc *websocket.Conn) *conn {
	ctx, cancel := context.WithCancel(context.Background())
	c := &conn{
		h: h, ws: wsc, userID: userID, log: h.log.With("user_hash", UserHash(userID)),
		ctx: ctx, cancel: cancel, ctrl: make(chan frame, ctrlQueue), data: make(chan frame, h.cfg.QueueSize),
		live: make(chan frame, h.cfg.LiveQueue), follows: map[string]followRef{},
		subs: map[string]*sub{}, closeReq: make(chan closeMsg, 1),
	}
	c.closeFn = func(code websocket.StatusCode, reason string) {
		// The writer owns the close: it flushes queued control replies (e.g. the error that
		// explains the close) and then performs the closing handshake. Never blocks the caller,
		// which may be the tick loop. If the writer already exited, the connection is dead.
		select {
		case c.closeReq <- closeMsg{code, reason}:
		default:
		}
	}
	return c
}

func (c *conn) close(code websocket.StatusCode, reason string) {
	c.closeOnce.Do(func() { c.closeFn(code, reason) })
}

// finish flushes control replies and performs the closing handshake (writer goroutine only).
func (c *conn) finish(m closeMsg) {
	c.flushCtrl(time.Second)
	_ = c.ws.Close(m.code, m.reason)
}

// flushCtrl writes queued control replies before a close, within budget.
func (c *conn) flushCtrl(budget time.Duration) {
	ctx, cancel := context.WithTimeout(c.ctx, budget)
	defer cancel()
	for {
		select {
		case f := <-c.ctrl:
			if c.ws.Write(ctx, websocket.MessageText, f.b) != nil {
				return
			}
			mSent.WithLabelValues(f.typ).Inc()
		default:
			return
		}
	}
}

func (c *conn) dropSubs() {
	c.mu.Lock()
	var removed []*sub
	for id, s := range c.subs {
		mSubs.WithLabelValues(s.channel).Dec()
		delete(c.subs, id)
		removed = append(removed, s)
	}
	c.mu.Unlock()
	for _, s := range removed {
		c.h.live.idx.removeSub(c, s)
	}
	c.dropFollows()
}

// ---- reading

func (c *conn) readLoop() {
	for {
		rctx, cancel := context.WithTimeout(c.ctx, c.h.cfg.IdleTimeout)
		typ, data, err := c.ws.Read(rctx)
		cancel()
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			c.sendError(CodeInvalidMessage, "send JSON text frames")
			continue
		}
		c.handle(data)
	}
}

func (c *conn) handle(data []byte) {
	var env struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(data, &env) != nil {
		c.sendError(CodeInvalidMessage, "message must be a JSON object with a type")
		return
	}
	bad := func() { c.sendError(CodeInvalidMessage, "malformed "+env.Type+" message") }
	switch env.Type {
	case "subscribe":
		var m contracts.WsClientSubscribe
		if json.Unmarshal(data, &m) != nil {
			bad()
			return
		}
		c.subscribe(m)
	case "unsubscribe":
		var m contracts.WsClientUnsubscribe
		if json.Unmarshal(data, &m) != nil || m.SubID == "" {
			bad()
			return
		}
		c.unsubscribe(m.SubID)
	case "ping":
		var m contracts.WsClientPing
		if json.Unmarshal(data, &m) != nil {
			bad()
			return
		}
		c.sendCtrl("pong", contracts.WsPong{Type: "pong", T: m.T})
	case "follow", "unfollow":
		var m contracts.WsClientFollow
		if json.Unmarshal(data, &m) != nil || !positions.ValidICAO(m.Icao24) {
			bad()
			return
		}
		if env.Type == "follow" {
			c.follow(m.Icao24)
		} else {
			c.unfollow(m.Icao24)
		}
	case "player_report":
		var m contracts.WsClientPlayerReport
		if json.Unmarshal(data, &m) != nil {
			bad()
			return
		}
		if m.LatencyMs > 0 && m.LatencyMs <= 10*60*1000 {
			mA2E.Observe(float64(m.LatencyMs) / 1000)
		}
	default:
		c.sendError(CodeInvalidMessage, "unknown message type")
	}
}

func (c *conn) count(channel string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, s := range c.subs {
		if s.channel == channel {
			n++
		}
	}
	return n
}

func (c *conn) subscribe(m contracts.WsClientSubscribe) {
	limit, ok := subLimits[m.Channel]
	if !ok {
		c.sendError(CodeUnsupportedChannel, "channel must be feed, bbox or aircraft")
		return
	}
	s := &sub{channel: m.Channel}
	switch m.Channel {
	case "bbox":
		if !ValidBbox(m.Bbox) {
			c.sendError(CodeInvalidBbox, "bbox must be [w,s,e,n] with w<e, s<n, |lat|<=90, |lon|<=180 and at most 5 degrees per side")
			return
		}
		copy(s.bbox[:], m.Bbox)
	case "aircraft":
		if m.Icao24 == nil || !positions.ValidICAO(*m.Icao24) {
			c.sendError(CodeInvalidMessage, "icao24 must be 6 lowercase hex digits")
			return
		}
		s.icao24 = *m.Icao24
	case "feed":
		id, err := uuid.Parse(deref(m.FeedID))
		if err != nil {
			c.sendError(CodeInvalidMessage, "feed_id must be a UUID")
			return
		}
		s.feedID = id.String()
	}
	if c.count(m.Channel) >= limit {
		c.sendError(CodeTooManySubscriptions, "at most 3 feed, 1 bbox and 1 aircraft subscription per connection")
		return
	}

	ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
	defer cancel()
	v, err := c.viewer(ctx)
	if errors.Is(err, store.ErrNotFound) {
		c.sendError(CodeUnauthorized, "account deleted")
		c.close(websocket.StatusPolicyViolation, "account deleted")
		return
	}
	if err != nil {
		c.unavailable(err)
		return
	}
	p := c.h.cfg.Policy
	switch m.Channel {
	case "bbox":
		s.delay = p.BboxDelay(v, s.bbox)
	case "aircraft":
		s.delay = p.AircraftDelay(v)
	case "feed":
		// Only live feeds: pending_legal (Canada before sign-off) and unknown ids look the
		// same; disabled feeds are refused. UK/IN feeds cannot exist (schema CHECK).
		st, err := c.h.st.FeedLegalStatus(ctx, s.feedID)
		switch {
		case errors.Is(err, store.ErrNotFound) || (err == nil && st == "pending_legal"):
			c.sendError(CodeInvalidMessage, "no such feed")
			return
		case err != nil:
			c.unavailable(err)
			return
		case st != "live":
			c.sendError(CodeInvalidMessage, "this feed has been taken off air")
			return
		}
		s.delay = p.FeedDelay(v, s.feedID)
		s.premium = v.Premium
	}
	var status *feedStatusMsg
	if s.channel == "feed" {
		status = c.feedSnapshot(ctx, s)
	}

	// subscribe runs only on the read goroutine, so the count checked above still holds.
	c.mu.Lock()
	c.seq++
	s.id = "s" + strconv.Itoa(c.seq)
	c.subs[s.id] = s
	c.mu.Unlock()
	mSubs.WithLabelValues(s.channel).Inc()
	c.log.Debug("subscribed", "channel", s.channel, "delay_seconds", int(s.delay/time.Second))
	c.sendCtrl("subscribed", contracts.WsSubscribed{Type: "subscribed", SubID: s.id, Channel: s.channel, DelaySeconds: int(s.delay / time.Second)})
	if s.channel == "feed" {
		c.h.live.idx.addSub(c, s)
		if status != nil {
			status.Listeners = c.h.listenersFor(s.feedID, c.h.live.idx.count(s.feedID))
			c.sendCtrl("feed_status", status)
		}
	}
}

// unavailable handles a database failure: close with 1013 so the client reconnects with
// backoff (the contract has no error code for transient failures).
func (c *conn) unavailable(err error) {
	if c.ctx.Err() != nil {
		return
	}
	c.log.Warn("subscribe failed", "err", err)
	c.close(websocket.StatusTryAgainLater, "try again shortly")
}

func (c *conn) viewer(ctx context.Context) (Viewer, error) {
	t, err := c.h.st.TierFor(ctx, c.userID)
	if err != nil {
		return Viewer{}, err
	}
	home, err := c.h.st.Home(ctx, c.userID)
	if err != nil {
		return Viewer{}, err
	}
	return Viewer{Premium: t.Premium, HomeFeedID: home.FeedID, HasHome: home.HasPoint, HomeLat: home.Lat, HomeLon: home.Lon}, nil
}

func (c *conn) unsubscribe(id string) {
	c.mu.Lock()
	s, ok := c.subs[id]
	delete(c.subs, id)
	c.mu.Unlock()
	if !ok {
		c.sendError(CodeUnknownSubscription, "no subscription "+id)
		return
	}
	mSubs.WithLabelValues(s.channel).Dec()
	c.h.live.idx.removeSub(c, s)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// ---- writing

func (c *conn) sendError(code, msg string) {
	c.sendCtrl("error", contracts.WsError{Type: "error", Code: code, Message: msg})
}

func (c *conn) sendCtrl(typ string, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	select {
	case c.ctrl <- frame{typ, b}:
	default:
		mDropped.WithLabelValues(typ).Inc()
		c.log.Warn("closing client that is not reading")
		c.close(websocket.StatusPolicyViolation, "not reading")
	}
}

// enqueueData queues a positions frame without blocking. When the queue is full the oldest
// frame is dropped (the newest picture matters); full for longer than SlowClose closes.
func (c *conn) enqueueData(now time.Time, f frame) {
	select {
	case c.data <- f:
		c.fullSince = time.Time{}
		return
	default:
	}
	mDropped.WithLabelValues(f.typ).Inc()
	if c.fullSince.IsZero() {
		c.fullSince = now
	} else if now.Sub(c.fullSince) > c.h.cfg.SlowClose {
		mSlow.Inc()
		c.log.Warn("closing slow client", "full_for_ms", now.Sub(c.fullSince).Milliseconds())
		c.close(websocket.StatusPolicyViolation, "slow consumer")
		return
	}
	select {
	case <-c.data:
	default:
	}
	select {
	case c.data <- f:
	default:
	}
}

func (c *conn) writeLoop() {
	defer c.cancel()
	for {
		var f frame
		select { // control replies first, then live frames, then positions
		case <-c.ctx.Done():
			return
		case m := <-c.closeReq:
			c.finish(m)
			return
		case f = <-c.ctrl:
		default:
			select {
			case f = <-c.ctrl:
			case f = <-c.live:
			default:
				select {
				case <-c.ctx.Done():
					return
				case m := <-c.closeReq:
					c.finish(m)
					return
				case f = <-c.ctrl:
				case f = <-c.live:
				case f = <-c.data:
				}
			}
		}
		wctx, cancel := context.WithTimeout(c.ctx, c.h.cfg.WriteTimeout)
		err := c.ws.Write(wctx, websocket.MessageText, f.b)
		cancel()
		if err != nil { // the library already closed the connection
			return
		}
		mSent.WithLabelValues(f.typ).Inc()
	}
}

// tick sends one positions message per bbox/aircraft subscription, as of now - delay.
func (c *conn) tick(now time.Time, view func(time.Duration) []positions.Aircraft) {
	if c.ctx.Err() != nil {
		return
	}
	c.mu.Lock()
	subs := make([]sub, 0, len(c.subs))
	for _, s := range c.subs {
		if s.channel == "bbox" || s.channel == "aircraft" {
			subs = append(subs, *s)
		}
	}
	c.mu.Unlock()
	for _, s := range subs {
		list := []contracts.WsPositionAircraft{} // sent even when empty: keeps the client's map in sync
		for _, a := range view(s.delay) {
			if s.channel == "bbox" && !InBbox(s.bbox, a.Lat, a.Lon) || s.channel == "aircraft" && a.Icao24 != s.icao24 {
				continue
			}
			if c.h.pos.Blocked(a.Icao24) { // defense in depth: the buffer already drops them
				continue
			}
			list = append(list, a.Wire())
		}
		b, err := json.Marshal(positionsMsg{Type: "positions", SubID: s.id, T: now.Add(-s.delay).UTC().Format(TimeLayout), Aircraft: list})
		if err != nil {
			continue
		}
		c.enqueueData(now, frame{"positions", b})
	}
}

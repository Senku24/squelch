// Package ws is the WebSocket gateway at GET /v1/ws (contracts/websocket.md). WP7 delivers
// positions for bbox and aircraft subscriptions at 1 Hz with the tier delay; feed
// subscriptions are validated and acknowledged (captions and highlights arrive in WP8).
package ws

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/squelch/squelch/services/api/internal/auth"
	"github.com/squelch/squelch/services/api/internal/positions"
	"github.com/squelch/squelch/services/api/internal/problem"
	"github.com/squelch/squelch/services/api/internal/store"
)

// Store is what the gateway reads from Postgres.
type Store interface {
	TierFor(ctx context.Context, userID string) (store.Tier, error)
	Home(ctx context.Context, userID string) (store.Home, error)
	FeedLegalStatus(ctx context.Context, feedID string) (string, error)
}

// Positions is the fused picture (positions.Buffer).
type Positions interface {
	View(at time.Time) []positions.Aircraft
	Blocked(icao24 string) bool
}

// Config tunes the hub. Zero values take the defaults noted.
type Config struct {
	Policy       Policy
	Tick         time.Duration    // 1 s
	WriteTimeout time.Duration    // 5 s
	IdleTimeout  time.Duration    // 60 s without any client message (clients ping every 20 s)
	QueueSize    int              // 8 positions frames per connection
	SlowClose    time.Duration    // 10 s with a full queue closes the connection
	ReadLimit    int64            // 16 KiB per client message
	Now          func() time.Time // time.Now

	// Live fan-out (live.go). All optional.
	LiveQueue          int           // 64 live frames (captions, highlights, events) per connection
	FeedCheck          time.Duration // 15 s legal-status recheck of subscribed feeds (kill switch)
	ShedCaptionsConns  int           // > n connections: stop captions (0 off)
	ShedPositionsConns int           // > n connections: also thin positions to every 5th tick (0 off)
	Follow             FollowService
	FreeFollow         FreeFollowGate
	Listeners          Listeners
}

func (c *Config) defaults() {
	if c.Tick <= 0 {
		c.Tick = time.Second
	}
	if c.WriteTimeout <= 0 {
		c.WriteTimeout = 5 * time.Second
	}
	if c.IdleTimeout <= 0 {
		c.IdleTimeout = 60 * time.Second
	}
	if c.QueueSize <= 0 {
		c.QueueSize = 8
	}
	if c.SlowClose <= 0 {
		c.SlowClose = 10 * time.Second
	}
	if c.ReadLimit <= 0 {
		c.ReadLimit = 16 << 10
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.LiveQueue < 4 {
		c.LiveQueue = 64
	}
	if c.FeedCheck <= 0 {
		c.FeedCheck = 15 * time.Second
	}
	if c.Policy.FreeDelay <= 0 {
		c.Policy.FreeDelay = 60 * time.Second
	}
	if c.Policy.HomeRadiusNM <= 0 {
		c.Policy.HomeRadiusNM = 30
	}
}

var (
	mConns   = prometheus.NewGauge(prometheus.GaugeOpts{Name: "ws_connections", Help: "Open WebSocket connections."})
	mSent    = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "ws_messages_sent_total", Help: "WebSocket messages written by type."}, []string{"type"})
	mDropped = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "ws_messages_dropped_total", Help: "WebSocket messages dropped for slow clients by type."}, []string{"type"})
	mSubs    = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "ws_subscriptions", Help: "Active WebSocket subscriptions by channel."}, []string{"channel"})
	mSlow    = prometheus.NewCounter(prometheus.CounterOpts{Name: "ws_slow_client_closes_total", Help: "Connections closed because their queue stayed full."})
	mA2E     = prometheus.NewHistogram(prometheus.HistogramOpts{Name: "air_to_ear_seconds", Help: "Client-reported air-to-ear latency (player_report).",
		Buckets: []float64{0.5, 1, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10, 15, 30, 60, 90}})
)

// Metrics returns the gateway's collectors for registration.
func Metrics() []prometheus.Collector {
	return append([]prometheus.Collector{mConns, mSent, mDropped, mSubs, mSlow, mA2E}, liveMetrics()...)
}

// Hub accepts connections and fans positions out once per tick.
type Hub struct {
	cfg    Config
	tokens *auth.Tokens
	st     Store
	pos    Positions
	log    *slog.Logger

	mu     sync.Mutex
	conns  map[*conn]struct{}
	closed bool

	live     *liveState
	flagShed atomic.Int32
	ticks    uint64 // tick goroutine only
}

// New returns a hub. Call Run to start the 1 Hz fan-out.
func New(cfg Config, tokens *auth.Tokens, st Store, pos Positions, log *slog.Logger) *Hub {
	cfg.defaults()
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Hub{cfg: cfg, tokens: tokens, st: st, pos: pos, log: log.With("component", "ws"), conns: map[*conn]struct{}{}, live: newLiveState()}
}

// UserHash is the log-safe identity of a user (never log raw ids or emails).
func UserHash(userID string) string {
	h := sha256.Sum256([]byte(userID))
	return hex.EncodeToString(h[:8])
}

// ServeHTTP authenticates (?token= or Authorization: Bearer) and upgrades.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	tok := r.URL.Query().Get("token")
	if tok == "" {
		tok = auth.Bearer(r)
	}
	if tok == "" {
		problem.Write(w, http.StatusUnauthorized, problem.Unauthorized, "access token required (?token= or Authorization header)")
		return
	}
	claims, err := h.tokens.Verify(tok)
	if err != nil {
		problem.Write(w, http.StatusUnauthorized, problem.Unauthorized, "access token invalid or expired; refresh the session")
		return
	}
	h.mu.Lock()
	closed := h.closed
	h.mu.Unlock()
	if closed {
		problem.New(http.StatusServiceUnavailable, problem.Unavailable, "shutting down").WithRetryAfter(2 * time.Second).Write(w)
		return
	}
	wsc, err := websocket.Accept(w, r, nil)
	if err != nil {
		h.log.Debug("upgrade failed", "err", err)
		return
	}
	wsc.SetReadLimit(h.cfg.ReadLimit)
	c := h.newConn(claims.UserID(), wsc)
	if !h.add(c) {
		_ = wsc.Close(websocket.StatusGoingAway, "server shutting down")
		return
	}
	defer h.remove(c)
	c.log.Info("connected")
	go c.writeLoop()
	c.readLoop()
	c.log.Info("disconnected")
}

func (h *Hub) add(c *conn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return false
	}
	h.conns[c] = struct{}{}
	mConns.Inc()
	return true
}

func (h *Hub) remove(c *conn) {
	h.mu.Lock()
	_, ok := h.conns[c]
	delete(h.conns, c)
	h.mu.Unlock()
	if ok {
		mConns.Dec()
	}
	c.close(websocket.StatusNormalClosure, "")
	c.dropSubs()
}

func (h *Hub) snapshot() []*conn {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]*conn, 0, len(h.conns))
	for c := range h.conns {
		out = append(out, c)
	}
	return out
}

// Run sends positions every tick until ctx ends, then closes every connection.
func (h *Hub) Run(ctx context.Context) {
	t := time.NewTicker(h.cfg.Tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			h.mu.Lock()
			h.closed = true
			h.mu.Unlock()
			for _, c := range h.snapshot() {
				c.close(websocket.StatusGoingAway, "server shutting down")
			}
			return
		case <-t.C:
			h.Tick(h.cfg.Now())
		}
	}
}

// Tick sends one positions message per bbox/aircraft subscription. Views are computed once
// per distinct delay (in practice two: live and free_delay_seconds).
func (h *Hub) Tick(now time.Time) {
	now = now.Truncate(time.Millisecond)
	views := map[time.Duration][]positions.Aircraft{}
	view := func(d time.Duration) []positions.Aircraft {
		v, ok := views[d]
		if !ok {
			v = h.pos.View(now.Add(-d))
			views[d] = v
		}
		return v
	}
	conns := h.snapshot()
	h.expireFollows(now, conns)
	h.ticks++
	if h.updateShed(len(conns)) >= 2 && h.ticks%5 != 1 {
		return // shedding: positions every 5th tick
	}
	for _, c := range conns {
		c.tick(now, view)
	}
}

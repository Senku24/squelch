// Package hub fans live frames out to relay subscribers over the internal live stream
// (contracts/relay.md §2). Only live frames enter the hub; backfill never does.
package hub

import (
	"crypto/subtle"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/squelch/squelch/packages/edgekit/livestream"
	"github.com/squelch/squelch/services/ingest/internal/metrics"
)

const subBuffer = 1024 // records (~20 s of audio); a slower subscriber is dropped and reconnects

type sub struct {
	ch     chan livestream.Record
	closed bool
}

type feedHub struct {
	open *livestream.Record // current carrier's open record, for subscribers joining mid-carrier
	subs map[*sub]struct{}
}

// Hub is the per-instance live fan-out.
type Hub struct {
	mu    sync.Mutex
	feeds map[string]*feedHub
	token string
	owns  func(feedID string) bool
	log   *slog.Logger

	Subscribers atomic.Int64
	Dropped     atomic.Uint64
}

// New returns a hub. owns reports whether this instance holds the feed's lease.
func New(token string, owns func(string) bool, log *slog.Logger) *Hub {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Hub{feeds: map[string]*feedHub{}, token: token, owns: owns, log: log}
}

func (h *Hub) feed(id string) *feedHub {
	f := h.feeds[id]
	if f == nil {
		f = &feedHub{subs: map[*sub]struct{}{}}
		h.feeds[id] = f
	}
	return f
}

// Publish sends a live record to the feed's subscribers without blocking.
func (h *Hub) Publish(feedID string, r livestream.Record) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f := h.feed(feedID)
	switch r.Kind {
	case livestream.Open:
		rc := r
		f.open = &rc
	case livestream.Close:
		f.open = nil
	}
	for s := range f.subs {
		select {
		case s.ch <- r:
		default:
			h.Dropped.Add(1)
			h.log.Warn("live subscriber too slow; dropping it", "feed_id", feedID)
			delete(f.subs, s)
			s.closed = true
			close(s.ch)
		}
	}
}

// End closes a feed's open carrier (session ended mid-carrier) for subscribers.
func (h *Hub) End(feedID string, tsMs int64) {
	h.mu.Lock()
	open := h.feeds[feedID] != nil && h.feeds[feedID].open != nil
	h.mu.Unlock()
	if open {
		h.Publish(feedID, livestream.Record{Kind: livestream.Close, TsMs: tsMs, Payload: []byte("session_end")})
	}
}

func (h *Hub) subscribe(feedID string) (*sub, *livestream.Record) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f := h.feed(feedID)
	s := &sub{ch: make(chan livestream.Record, subBuffer)}
	f.subs[s] = struct{}{}
	var open *livestream.Record
	if f.open != nil {
		o := *f.open
		open = &o
	}
	return s, open
}

func (h *Hub) unsubscribe(feedID string, s *sub) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if f := h.feeds[feedID]; f != nil && !s.closed {
		delete(f.subs, s)
		s.closed = true
		close(s.ch)
	}
}

// ServeHTTP serves GET /internal/v1/feeds/{feed_id}/live.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(tok), []byte(h.token)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	feedID := r.PathValue("feed_id")
	if !h.owns(feedID) {
		http.Error(w, "feed not owned by this instance", http.StatusConflict)
		return
	}
	s, open := h.subscribe(feedID)
	defer h.unsubscribe(feedID, s)
	h.Subscribers.Add(1)
	metrics.LiveSubscribers.Inc()
	defer func() { h.Subscribers.Add(-1); metrics.LiveSubscribers.Dec() }()

	lw := livestream.NewWriter(w)
	if open != nil {
		if err := lw.Write(*open); err != nil {
			return
		}
	}
	hb := time.NewTicker(livestream.HeartbeatInterval)
	defer hb.Stop()
	batch := make([]livestream.Record, 0, 64)
	for {
		select {
		case <-r.Context().Done():
			return
		case <-hb.C:
			if !h.owns(feedID) {
				return // lease lost: the relay rediscovers the owner
			}
			if err := lw.Write(livestream.Record{Kind: livestream.Heartbeat, TsMs: time.Now().UnixMilli()}); err != nil {
				return
			}
		case rec, ok := <-s.ch:
			if !ok {
				return
			}
			batch = append(batch[:0], rec)
		drain:
			for len(batch) < cap(batch) {
				select {
				case rec, ok := <-s.ch:
					if !ok {
						break drain
					}
					batch = append(batch, rec)
				default:
					break drain
				}
			}
			if err := lw.Write(batch...); err != nil {
				return
			}
		}
	}
}

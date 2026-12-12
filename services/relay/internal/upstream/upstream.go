// Package upstream keeps one feed's live stream from its ingest owner (contracts/relay.md §1–§2):
// look up the Redis lease, dial live_url, read records, and reconnect after 3 s of silence with
// backoff from 200 ms to 2 s, rediscovering the owner every time.
package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/squelch/squelch/packages/edgekit/livestream"
)

// ErrNoLease means no ingest instance owns the feed right now.
var ErrNoLease = errors.New("upstream: no ingest lease for feed")

// LeaseKey is the Redis key of a feed's ingest lease.
func LeaseKey(feedID string) string { return "lease:ingest:feed:" + feedID }

// Leases finds the ingest owner of a feed.
type Leases interface {
	LiveURL(ctx context.Context, feedID string) (string, error)
}

// RedisLeases reads leases from Redis.
type RedisLeases struct{ Client redis.UniversalClient }

// LiveURL returns the lease's live_url, or ErrNoLease.
func (r RedisLeases) LiveURL(ctx context.Context, feedID string) (string, error) {
	v, err := r.Client.Get(ctx, LeaseKey(feedID)).Bytes()
	if errors.Is(err, redis.Nil) {
		return "", ErrNoLease
	}
	if err != nil {
		return "", err
	}
	var lease struct {
		Instance string `json:"instance"`
		LiveURL  string `json:"live_url"`
	}
	if err := json.Unmarshal(v, &lease); err != nil || lease.LiveURL == "" {
		return "", fmt.Errorf("upstream: bad lease for %s: %q", feedID, v)
	}
	return lease.LiveURL, nil
}

// Stream is an open record stream.
type Stream interface {
	Next() (livestream.Record, error)
	Close() error
}

// Source opens a feed's live stream from whoever owns it.
type Source interface {
	Open(ctx context.Context, feedID string) (Stream, error)
}

// LeaseSource resolves the owner from Leases and dials it with livestream.Dial.
type LeaseSource struct {
	Leases Leases
	Client *http.Client // no overall timeout: the body is endless
	Token  string       // INTERNAL_TOKEN
}

// Open implements Source.
func (s LeaseSource) Open(ctx context.Context, feedID string) (Stream, error) {
	url, err := s.Leases.LiveURL(ctx, feedID)
	if err != nil {
		return nil, err
	}
	r, c, err := livestream.Dial(ctx, s.Client, url, feedID, s.Token)
	if err != nil {
		return nil, err
	}
	return &stream{r: r, c: c}, nil
}

type stream struct {
	r *livestream.Reader
	c interface{ Close() error }
}

func (s *stream) Next() (livestream.Record, error) { return s.r.Next() }
func (s *stream) Close() error                     { return s.c.Close() }

// Handler receives records and connection state.
type Handler interface {
	Record(rec livestream.Record, at time.Time)
	Disconnected()
}

// Options tune Run (zero values use the contract's numbers).
type Options struct {
	ReadTimeout time.Duration // 3 s
	MinBackoff  time.Duration // 200 ms
	MaxBackoff  time.Duration // 2 s
	Now         func() time.Time
	OnConnected func(bool)
}

// Run keeps the stream for feedID open until ctx ends.
func Run(ctx context.Context, feedID string, src Source, h Handler, opt Options, log *slog.Logger) {
	if opt.ReadTimeout <= 0 {
		opt.ReadTimeout = livestream.ReadTimeout
	}
	if opt.MinBackoff <= 0 {
		opt.MinBackoff = 200 * time.Millisecond
	}
	if opt.MaxBackoff <= 0 {
		opt.MaxBackoff = 2 * time.Second
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.OnConnected == nil {
		opt.OnConnected = func(bool) {}
	}
	log = log.With("component", "relay", "feed_id", feedID)
	backoff := opt.MinBackoff
	var lastErr string
	for ctx.Err() == nil {
		n, err := session(ctx, feedID, src, h, opt)
		if n > 0 {
			backoff = opt.MinBackoff
		}
		if ctx.Err() != nil {
			return
		}
		if msg := err.Error(); msg != lastErr { // log state changes, not every retry
			lvl := slog.LevelWarn
			if errors.Is(err, ErrNoLease) {
				lvl = slog.LevelInfo
			}
			log.Log(ctx, lvl, "upstream unavailable", "err", err, "records", n)
			lastErr = msg
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(2*backoff, opt.MaxBackoff)
	}
}

// session runs one connection and returns how many records it delivered.
func session(ctx context.Context, feedID string, src Source, h Handler, opt Options) (int, error) {
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s, err := src.Open(sctx, feedID)
	if err != nil {
		return 0, err
	}
	var once sync.Once
	closeStream := func() { once.Do(func() { _ = s.Close() }) }
	defer closeStream()
	watchdog := time.AfterFunc(opt.ReadTimeout, closeStream)
	defer watchdog.Stop()
	opt.OnConnected(true)
	defer func() {
		opt.OnConnected(false)
		h.Disconnected()
	}()
	n := 0
	for {
		rec, err := s.Next()
		if err != nil {
			if ctx.Err() == nil && !watchdog.Stop() {
				return n, fmt.Errorf("no record for %s", opt.ReadTimeout)
			}
			return n, fmt.Errorf("stream ended: %w", err)
		}
		watchdog.Reset(opt.ReadTimeout)
		n++
		h.Record(rec, opt.Now())
	}
}

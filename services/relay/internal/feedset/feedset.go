// Package feedset keeps the set of feeds the relay serves in step with Postgres: every refresh
// it reads `feed.legal_status = 'live'`, starts a packager and upstream for new feeds and stops
// feeds that are no longer live (the kill switch: the origin answers 404 at once).
package feedset

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/squelch/squelch/services/relay/internal/metrics"
	"github.com/squelch/squelch/services/relay/internal/packager"
	"github.com/squelch/squelch/services/relay/internal/upstream"
)

// Source lists the feeds that are live.
type Source interface {
	LiveFeeds(ctx context.Context) ([]string, error)
}

// PG reads live feeds from Postgres.
type PG struct{ Pool *pgxpool.Pool }

// LiveFeeds implements Source.
func (p PG) LiveFeeds(ctx context.Context) ([]string, error) {
	rows, err := p.Pool.Query(ctx, `SELECT id::text FROM feed WHERE legal_status = 'live'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// Manager owns the running feeds.
type Manager struct {
	Source   Source
	Upstream upstream.Source
	Packager packager.Config
	Shared   *packager.Shared
	Clock    packager.Clock
	Metrics  *metrics.Metrics
	Log      *slog.Logger
	// UpstreamOptions are passed to upstream.Run (Now and OnConnected are filled in).
	UpstreamOptions upstream.Options

	mu    sync.RWMutex
	feeds map[string]*running
	ready atomic.Bool
	wg    sync.WaitGroup
}

type running struct {
	feed   *packager.Feed
	cancel context.CancelFunc
}

// Get returns a served feed.
func (m *Manager) Get(id string) (*packager.Feed, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, ok := m.feeds[id]
	if !ok {
		return nil, false
	}
	return r.feed, true
}

// Ready reports whether the feed set has been read at least once.
func (m *Manager) Ready() bool { return m.ready.Load() }

// Run refreshes every interval until ctx ends, then stops every feed.
func (m *Manager) Run(ctx context.Context, interval time.Duration) {
	m.Refresh(ctx)
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			m.Reconcile(ctx, nil)
			m.wg.Wait()
			return
		case <-t.C:
			m.Refresh(ctx)
		}
	}
}

// Refresh reads the source and reconciles. On error the current set is kept: a Postgres
// outage must not cut audio (BACKEND.md §4), and the kill switch applies once it is back.
func (m *Manager) Refresh(ctx context.Context) {
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	ids, err := m.Source.LiveFeeds(qctx)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			m.Metrics.FeedRefreshErrors.Inc()
			m.Log.Error("read live feeds", "component", "relay", "err", err)
		}
		return
	}
	m.Reconcile(ctx, ids)
	m.ready.Store(true)
}

// Reconcile starts feeds in ids that are not running and stops running feeds not in ids.
func (m *Manager) Reconcile(ctx context.Context, ids []string) {
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.feeds == nil {
		m.feeds = map[string]*running{}
	}
	for _, id := range slices.Sorted(maps.Keys(m.feeds)) {
		if !want[id] {
			m.feeds[id].cancel()
			delete(m.feeds, id)
			m.Metrics.ForgetFeed(id)
			m.Log.Info("feed stopped", "component", "relay", "feed_id", id)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(want)) {
		if _, ok := m.feeds[id]; ok || ctx.Err() != nil {
			continue
		}
		fctx, cancel := context.WithCancel(ctx)
		f, err := packager.New(fctx, id, m.Packager, m.Shared, m.Clock, m.Metrics, m.Log)
		if err != nil {
			cancel()
			m.Log.Error("start feed", "component", "relay", "feed_id", id, "err", err)
			continue
		}
		m.feeds[id] = &running{feed: f, cancel: cancel}
		opt := m.UpstreamOptions
		opt.Now = m.Clock.Now
		opt.OnConnected = func(up bool) {
			v := 0.0
			if up {
				v = 1
			}
			if fctx.Err() == nil {
				m.Metrics.UpstreamConnected.WithLabelValues(id).Set(v)
			}
		}
		m.wg.Add(2)
		go func() { defer m.wg.Done(); f.Run() }()
		go func() { defer m.wg.Done(); upstream.Run(fctx, id, m.Upstream, f, opt, m.Log) }()
		m.Log.Info("feed started", "component", "relay", "feed_id", id)
	}
	m.Metrics.FeedsServed.Set(float64(len(m.feeds)))
}

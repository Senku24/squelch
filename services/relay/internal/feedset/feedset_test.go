package feedset

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/squelch/squelch/services/relay/internal/metrics"
	"github.com/squelch/squelch/services/relay/internal/packager"
	"github.com/squelch/squelch/services/relay/internal/track"
	"github.com/squelch/squelch/services/relay/internal/upstream"
)

type source struct {
	mu  sync.Mutex
	ids []string
	err error
}

func (s *source) LiveFeeds(context.Context) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ids, s.err
}

type noUpstream struct{}

func (noUpstream) Open(context.Context, string) (upstream.Stream, error) {
	return nil, upstream.ErrNoLease
}

type clock struct{}

func (clock) Now() time.Time { return time.Now() }

func TestReconcileAndKillSwitch(t *testing.T) {
	shared, err := packager.NewShared()
	if err != nil {
		t.Skip("libopus unavailable:", err)
	}
	src := &source{ids: []string{"a", "b"}}
	m := metrics.New()
	mgr := &Manager{Source: src, Upstream: noUpstream{}, Shared: shared, Clock: clock{}, Metrics: m,
		Packager: packager.Config{JitterMs: 200, Retention: 120 * time.Second}, Log: slog.New(slog.DiscardHandler)}
	ctx, cancel := context.WithCancel(context.Background())
	if mgr.Ready() {
		t.Fatal("ready before the first read")
	}
	mgr.Refresh(ctx)
	if !mgr.Ready() || testutil.ToFloat64(m.FeedsServed) != 2 {
		t.Fatalf("ready %v, served %v", mgr.Ready(), testutil.ToFloat64(m.FeedsServed))
	}
	fa, ok := mgr.Get("a")
	if !ok {
		t.Fatal("feed a not served")
	}
	// A Postgres outage keeps the current set (audio must not stop).
	src.mu.Lock()
	src.err = errors.New("db down")
	src.mu.Unlock()
	mgr.Refresh(ctx)
	if _, ok := mgr.Get("a"); !ok || testutil.ToFloat64(m.FeedRefreshErrors) != 1 {
		t.Fatal("outage dropped feeds")
	}
	// Kill switch: a is no longer live.
	src.mu.Lock()
	src.ids, src.err = []string{"b"}, nil
	src.mu.Unlock()
	mgr.Refresh(ctx)
	if _, ok := mgr.Get("a"); ok {
		t.Fatal("killed feed still served")
	}
	if got, _ := mgr.Get("b"); got == nil {
		t.Fatal("feed b lost")
	}
	// The removed feed's packager stops and closes its tracks (a closed track ignores parts).
	deadline := time.Now().Add(2 * time.Second)
	for {
		fa.Opus.Publish(track.Part{Index: 1})
		if _, _, ok := fa.Opus.Range(); !ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("killed feed's track not closed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	mgr.Reconcile(ctx, nil)
	mgr.wg.Wait()
}

package upstream

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/squelch/squelch/packages/edgekit/livestream"
)

const feed = "feed-a"

func TestRedisLeases(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	l := RedisLeases{Client: rdb}
	ctx := context.Background()
	if _, err := l.LiveURL(ctx, feed); !errors.Is(err, ErrNoLease) {
		t.Fatalf("no lease: %v", err)
	}
	_ = mr.Set(LeaseKey(feed), `{"instance":"i-1"}`)
	if _, err := l.LiveURL(ctx, feed); err == nil {
		t.Fatal("lease without live_url accepted")
	}
	_ = mr.Set(LeaseKey(feed), `{"instance":"i-1","live_url":"http://10.0.0.5:8090"}`)
	if u, err := l.LiveURL(ctx, feed); err != nil || u != "http://10.0.0.5:8090" {
		t.Fatalf("%q %v", u, err)
	}
	if LeaseKey(feed) != "lease:ingest:feed:feed-a" {
		t.Fatal(LeaseKey(feed))
	}
}

type recorder struct {
	mu    sync.Mutex
	recs  []livestream.Record
	drops int
	got   chan struct{}
}

func (r *recorder) Record(rec livestream.Record, _ time.Time) {
	r.mu.Lock()
	r.recs = append(r.recs, rec)
	r.mu.Unlock()
	if rec.Kind == livestream.Audio && rec.Seq == 100 {
		close(r.got)
	}
}

func (r *recorder) Disconnected() { r.mu.Lock(); r.drops++; r.mu.Unlock() }

// ingest fakes one ingest instance's live endpoint.
func ingest(t *testing.T, token string, serve func(w *livestream.Writer, r *http.Request)) *httptest.Server {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != livestream.Path(feed) {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		serve(livestream.NewWriter(w), r)
	}))
	t.Cleanup(s.Close)
	return s
}

func TestReconnectsToNewOwnerAfterSilence(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	ownerB := ingest(t, "tok", func(w *livestream.Writer, r *http.Request) {
		_ = w.Write(livestream.Record{Kind: livestream.Open, Payload: []byte("trace")},
			livestream.Record{Kind: livestream.Audio, Seq: 100, Payload: []byte{0x48}})
		<-r.Context().Done()
	})
	ownerA := ingest(t, "tok", func(w *livestream.Writer, r *http.Request) {
		_ = w.Write(livestream.Record{Kind: livestream.Open}, livestream.Record{Kind: livestream.Audio, Seq: 1, Payload: []byte{0x48}})
		// Lease moves to B; A goes silent (no heartbeats) without closing.
		_ = mr.Set(LeaseKey(feed), `{"instance":"b","live_url":"`+ownerB.URL+`"}`)
		<-r.Context().Done()
	})
	_ = mr.Set(LeaseKey(feed), `{"instance":"a","live_url":"`+ownerA.URL+`"}`)

	rec := &recorder{got: make(chan struct{})}
	var connMu sync.Mutex
	var states []bool
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(ctx, feed, LeaseSource{Leases: RedisLeases{Client: rdb}, Client: http.DefaultClient, Token: "tok"}, rec,
			Options{ReadTimeout: 200 * time.Millisecond, MinBackoff: 10 * time.Millisecond, MaxBackoff: 50 * time.Millisecond,
				OnConnected: func(up bool) { connMu.Lock(); states = append(states, up); connMu.Unlock() }},
			slog.New(slog.DiscardHandler))
	}()
	select {
	case <-rec.got:
	case <-time.After(5 * time.Second):
		t.Fatal("never reached the new owner")
	}
	cancel()
	<-done
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if rec.drops < 1 || rec.recs[0].Kind != livestream.Open || rec.recs[1].Seq != 1 {
		t.Fatalf("drops %d, records %+v", rec.drops, rec.recs)
	}
	connMu.Lock()
	defer connMu.Unlock()
	if len(states) < 3 || !states[0] || states[1] {
		t.Fatalf("connection states %v", states)
	}
}

func TestBadTokenAndMissingLeaseRetry(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	owner := ingest(t, "right", func(w *livestream.Writer, r *http.Request) {
		_ = w.Write(livestream.Record{Kind: livestream.Open}, livestream.Record{Kind: livestream.Audio, Seq: 100})
		<-r.Context().Done()
	})
	src := LeaseSource{Leases: RedisLeases{Client: rdb}, Client: http.DefaultClient, Token: "wrong"}
	if _, err := src.Open(context.Background(), feed); !errors.Is(err, ErrNoLease) {
		t.Fatalf("no lease: %v", err)
	}
	_ = mr.Set(LeaseKey(feed), `{"instance":"a","live_url":"`+owner.URL+`"}`)
	if _, err := src.Open(context.Background(), feed); err == nil {
		t.Fatal("wrong token accepted")
	}
	src.Token = "right"
	s, err := src.Open(context.Background(), feed)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if r, err := s.Next(); err != nil || r.Kind != livestream.Open {
		t.Fatalf("%+v %v", r, err)
	}
}

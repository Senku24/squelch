package hub

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/squelch/squelch/packages/edgekit/livestream"
)

func serve(t *testing.T, h *Hub) *httptest.Server {
	mux := http.NewServeMux()
	mux.Handle("GET /internal/v1/feeds/{feed_id}/live", h)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

func nextNonHeartbeat(t *testing.T, r *livestream.Reader) livestream.Record {
	t.Helper()
	for {
		rec, err := r.Next()
		if err != nil {
			t.Fatal(err)
		}
		if rec.Kind != livestream.Heartbeat {
			return rec
		}
	}
}

func TestAuthAndOwnership(t *testing.T) {
	h := New("tok-0123456789abcdef", func(id string) bool { return id == "mine" }, nil)
	ts := serve(t, h)
	req, _ := http.NewRequest(http.MethodGet, ts.URL+livestream.Path("mine"), nil)
	req.Header.Set("Authorization", "Bearer wrong")
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token: %v %v", resp, err)
	}
	if _, _, err := livestream.Dial(context.Background(), http.DefaultClient, ts.URL, "other", "tok-0123456789abcdef"); !errors.Is(err, livestream.ErrNotOwner) {
		t.Fatalf("not owner: %v", err)
	}
}

func TestSyntheticOpenHeartbeatAndOrder(t *testing.T) {
	var owned atomic.Bool
	owned.Store(true)
	h := New("tok-0123456789abcdef", func(string) bool { return owned.Load() }, nil)
	ts := serve(t, h)

	h.Publish("f", livestream.Record{Kind: livestream.Open, TsMs: 1000, Payload: []byte("trace")})
	h.Publish("f", livestream.Record{Kind: livestream.Audio, Seq: 1, TsMs: 1000, Payload: []byte{1}})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, c, err := livestream.Dial(ctx, http.DefaultClient, ts.URL, "f", "tok-0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if rec := nextNonHeartbeat(t, r); rec.Kind != livestream.Open || string(rec.Payload) != "trace" {
		t.Fatalf("first record = %+v, want the synthetic open", rec)
	}
	waitSubs(t, h, 1)
	h.Publish("f", livestream.Record{Kind: livestream.Audio, Seq: 2, TsMs: 1020, Payload: []byte{2}})
	h.End("f", 1040)
	if rec := nextNonHeartbeat(t, r); rec.Kind != livestream.Audio || rec.Seq != 2 {
		t.Fatalf("audio = %+v", rec)
	}
	if rec := nextNonHeartbeat(t, r); rec.Kind != livestream.Close {
		t.Fatalf("end = %+v, want close", rec)
	}
	// Heartbeats keep flowing while idle.
	start := time.Now()
	rec, err := r.Next()
	if err != nil || rec.Kind != livestream.Heartbeat || time.Since(start) > 2*livestream.HeartbeatInterval {
		t.Fatalf("heartbeat: %+v %v", rec, err)
	}
	// Losing the lease ends the stream.
	owned.Store(false)
	for {
		if _, err := r.Next(); err != nil {
			break
		}
	}
	waitSubs(t, h, 0)
}

func waitSubs(t *testing.T, h *Hub, n int64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for h.Subscribers.Load() != n {
		if time.Now().After(deadline) {
			t.Fatalf("subscribers = %d, want %d", h.Subscribers.Load(), n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

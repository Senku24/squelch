package adsblol

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/squelch/squelch/services/fusion/internal/track"
)

func TestBreaker(t *testing.T) {
	now := time.Unix(0, 0)
	b := NewBreaker(3, 10*time.Second, 40*time.Second)
	for range 2 {
		b.Failure(now)
	}
	if !b.Allow(now) || b.State(now) != Closed {
		t.Fatal("tripped before the threshold")
	}
	b.Failure(now)
	if b.Allow(now) || b.State(now) != Open {
		t.Fatal("not open after 3 failures")
	}
	now = now.Add(10 * time.Second)
	if !b.Allow(now) {
		t.Fatal("no probe after cooldown")
	}
	if b.Allow(now) {
		t.Fatal("two concurrent probes in half-open")
	}
	b.Failure(now) // failed probe doubles the cooldown
	if b.Allow(now.Add(19*time.Second)) || !b.Allow(now.Add(20*time.Second)) {
		t.Fatal("cooldown did not double to 20 s")
	}
	b.Failure(now.Add(20 * time.Second))
	b.Allow(now.Add(60 * time.Second))
	b.Failure(now.Add(60 * time.Second)) // 80 s capped at Max 40 s
	if !b.Allow(now.Add(100 * time.Second)) {
		t.Fatal("cooldown exceeded Max")
	}
	b.Success()
	if b.State(now) != Closed || !b.Allow(now) {
		t.Fatal("success did not close")
	}
	b.Trip(now, 5*time.Minute)
	if b.Allow(now.Add(4*time.Minute)) || !b.Allow(now.Add(5*time.Minute)) {
		t.Fatal("trip duration not honoured")
	}
}

const sample = `{"now": 1765468800000, "total": 6, "ac": [
 {"hex":"a4c2f1","flight":"UAL574  ","r":"N12345","t":"B738","category":"A3","lat":37.6,"lon":-122.3,"alt_baro":1900,"gs":150.2,"track":284.1,"baro_rate":-704,"squawk":"4521","seen_pos":0.4,"dbFlags":0},
 {"hex":"a0b1c2","lat":37.61,"lon":-122.37,"alt_baro":"ground","gs":12,"seen_pos":2,"dbFlags":0},
 {"hex":"a81c3e","flight":"N617XY","lat":37.55,"lon":-122.29,"alt_baro":2500,"seen_pos":1,"dbFlags":8},
 {"hex":"adf7c7","lat":37.5,"lon":-122.2,"alt_baro":3000,"seen_pos":1,"dbFlags":4},
 {"hex":"~2a0b1c","lat":37.5,"lon":-122.2,"alt_baro":3000,"seen_pos":1},
 {"hex":"a11111","lat":37.5,"lon":-122.2,"alt_baro":3000,"seen_pos":45},
 {"hex":"a22222","alt_baro":3000,"seen_pos":1}
]}`

func TestFetchParsesAndFilters(t *testing.T) {
	var gotPath, gotKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotKey = r.URL.Path, r.Header.Get("x-api-key")
		_, _ = w.Write([]byte(sample))
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL, Key: "k-test"}
	obs, err := c.Fetch(context.Background(), Area{Name: "KSFO", Lat: 37.6213, Lon: -122.379, RadiusNM: 40})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v2/lat/37.6213/lon/-122.3790/dist/40" || gotKey != "k-test" {
		t.Fatalf("path %q key %q", gotPath, gotKey)
	}
	if len(obs) != 2 {
		t.Fatalf("kept %d fixes, want 2 (LADD, PIA, non-ICAO, stale and position-less dropped): %+v", len(obs), obs)
	}
	a := obs[0]
	if a.Icao24 != "a4c2f1" || *a.Callsign != "UAL574" || *a.Registration != "N12345" || *a.TypeCode != "B738" ||
		*a.AltFt != 1900 || *a.VrateFpm != -704 || a.OnGround || a.Source != track.SourceADSBLol {
		t.Fatalf("first fix: %+v", a)
	}
	if want := time.UnixMilli(1765468800000 - 400).UTC(); !a.Ts.Equal(want) {
		t.Fatalf("ts %v, want now - seen_pos = %v", a.Ts, want)
	}
	if g := obs[1]; !g.OnGround || g.AltFt != nil || g.Callsign != nil {
		t.Fatalf("ground fix: %+v", g)
	}
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func TestPollerOutageAndRecovery(t *testing.T) {
	var status atomic.Int32
	status.Store(500)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		if s := int(status.Load()); s != 200 {
			if s == 429 {
				w.Header().Set("Retry-After", "600")
			}
			w.WriteHeader(s)
			return
		}
		_, _ = w.Write([]byte(sample))
	}))
	defer srv.Close()
	clk := &fakeClock{t: time.Unix(1765468800, 0)}
	var published []track.Obs
	p := &Poller{
		Client: &Client{Base: srv.URL}, Breaker: NewBreaker(3, 30*time.Second, 5*time.Minute),
		Blocked: func(icao string, reg *string) bool { return reg != nil && *reg == "N12345" },
		Publish: func(_ context.Context, o []track.Obs) error { published = append(published, o...); return nil },
		Log:     slog.New(slog.DiscardHandler), Now: clk.Now,
	}
	area := Area{Name: "KSFO", Lat: 37.6, Lon: -122.4, RadiusNM: 40}
	ctx := context.Background()
	for range 10 {
		p.PollOnce(ctx, area)
		clk.Add(time.Second)
	}
	if hits.Load() != 3 || p.Breaker.State(clk.Now()) != Open {
		t.Fatalf("outage: %d requests (want 3 then open), state %s", hits.Load(), p.Breaker.State(clk.Now()))
	}
	status.Store(200)
	clk.Add(30 * time.Second)
	p.PollOnce(ctx, area)
	if p.Breaker.State(clk.Now()) != Closed || hits.Load() != 4 {
		t.Fatalf("recovery probe: state %s, hits %d", p.Breaker.State(clk.Now()), hits.Load())
	}
	if len(published) != 1 || published[0].Icao24 != "a0b1c2" {
		t.Fatalf("published %+v (registration-blocked a4c2f1 must be dropped)", published)
	}
	status.Store(429)
	p.PollOnce(ctx, area)
	clk.Add(9 * time.Minute)
	p.PollOnce(ctx, area)
	if hits.Load() != 5 {
		t.Fatalf("polled during Retry-After: hits %d", hits.Load())
	}
}

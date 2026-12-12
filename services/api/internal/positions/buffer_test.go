package positions

import (
	"sync"
	"testing"
	"time"

	contracts "github.com/squelch/squelch/packages/contracts/go"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }
func newClock() *clock               { return &clock{t: time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)} }
func fused(icao string, ts time.Time, lat, lon float64) contracts.TopicPositionFused {
	cs := "UAL1 "
	return contracts.TopicPositionFused{SchemaVersion: 1, Icao24: icao, Ts: ts, Lat: lat, Lon: lon, Phase: "cruise", Callsign: &cs}
}

func newBuf(c *clock) *Buffer {
	b := NewBuffer(Options{Keep: 100 * time.Second, Now: c.Now})
	b.SetBlocked(nil)
	return b
}

func find(v []Aircraft, icao string) (Aircraft, bool) {
	for _, a := range v {
		if a.Icao24 == icao {
			return a, true
		}
	}
	return Aircraft{}, false
}

func TestDelayedView(t *testing.T) {
	c := newClock()
	b := newBuf(c)
	start := c.Now()
	// One point per second for 90 s; latitude encodes the second.
	for i := 0; i < 90; i++ {
		c.Add(time.Second)
		if !b.Ingest(fused("a4c2f1", c.Now(), 37+float64(i)/1000, -122)) {
			t.Fatalf("point %d dropped", i)
		}
	}
	now := c.Now()
	live, ok := find(b.View(now), "a4c2f1")
	if !ok || !live.Ts.Equal(now) {
		t.Fatalf("live view = %+v %v", live, ok)
	}
	delayed, ok := find(b.View(now.Add(-60*time.Second)), "a4c2f1")
	if !ok || !delayed.Ts.Equal(now.Add(-60*time.Second)) {
		t.Fatalf("delayed view ts = %v, want %v", delayed.Ts, now.Add(-60*time.Second))
	}
	if delayed.Lat >= live.Lat {
		t.Fatalf("delayed view is not older: %v vs %v", delayed.Lat, live.Lat)
	}
	if delayed.Callsign == nil || *delayed.Callsign != "UAL1" {
		t.Fatalf("callsign not trimmed: %v", delayed.Callsign)
	}
	// Before the first point: nothing.
	if _, ok := find(b.View(start), "a4c2f1"); ok {
		t.Fatal("aircraft visible before its first point")
	}
}

func TestStaleAfter30s(t *testing.T) {
	c := newClock()
	b := newBuf(c)
	b.Ingest(fused("a4c2f1", c.Now(), 37, -122))
	if _, ok := find(b.View(c.Now().Add(30*time.Second)), "a4c2f1"); !ok {
		t.Fatal("hidden at exactly 30 s")
	}
	if _, ok := find(b.View(c.Now().Add(31*time.Second)), "a4c2f1"); ok {
		t.Fatal("visible after 30 s without updates")
	}
}

func TestBlockedOnIngestAndRefresh(t *testing.T) {
	c := newClock()
	b := NewBuffer(Options{Now: c.Now})
	if b.Ingest(fused("a4c2f1", c.Now(), 37, -122)) {
		t.Fatal("ingested before the block list loaded (must fail closed)")
	}
	if !b.Blocked("a4c2f1") {
		t.Fatal("Blocked must be true before the first load")
	}
	b.SetBlocked(map[string]bool{"A81C3E": true})
	if b.Ingest(fused("a81c3e", c.Now(), 37, -122)) {
		t.Fatal("blocked aircraft ingested")
	}
	if !b.Ingest(fused("a4c2f1", c.Now(), 37, -122)) || !b.Ingest(fused("a9e3b2", c.Now(), 37.1, -122)) {
		t.Fatal("normal aircraft dropped")
	}
	b.SetBlocked(map[string]bool{"a81c3e": true, "a9e3b2": true}) // refresh adds a9e3b2
	v := b.View(c.Now())
	if _, ok := find(v, "a9e3b2"); ok || b.Len() != 1 {
		t.Fatalf("refresh did not purge: %+v", v)
	}
	if _, ok := find(v, "a4c2f1"); !ok {
		t.Fatal("unblocked aircraft lost")
	}
}

func TestIngestValidationAndOrdering(t *testing.T) {
	c := newClock()
	b := newBuf(c)
	now := c.Now()
	for name, m := range map[string]contracts.TopicPositionFused{
		"bad icao":  fused("XYZ123", now, 37, -122),
		"bad lat":   fused("a4c2f1", now, 91, -122),
		"schema":    {SchemaVersion: 2, Icao24: "a4c2f1", Ts: now},
		"future":    fused("a4c2f1", now.Add(time.Minute), 37, -122),
		"too old":   fused("a4c2f1", now.Add(-101*time.Second), 37, -122),
		"zero time": fused("a4c2f1", time.Time{}, 37, -122),
	} {
		if b.Ingest(m) {
			t.Errorf("%s: accepted", name)
		}
	}
	// Out of order and same-second updates.
	b.Ingest(fused("a4c2f1", now.Add(-10*time.Second), 1, 0))
	b.Ingest(fused("a4c2f1", now.Add(-20*time.Second), 2, 0))
	b.Ingest(fused("a4c2f1", now.Add(-10*time.Second+300*time.Millisecond), 3, 0)) // same second, newer
	b.Ingest(fused("a4c2f1", now.Add(-10*time.Second+100*time.Millisecond), 4, 0)) // same second, older: ignored
	if a, _ := find(b.View(now.Add(-15*time.Second)), "a4c2f1"); a.Lat != 2 {
		t.Fatalf("view at -15 s = %v, want 2", a.Lat)
	}
	if a, _ := find(b.View(now), "a4c2f1"); a.Lat != 3 {
		t.Fatalf("view now = %v, want 3", a.Lat)
	}
}

func TestPrune(t *testing.T) {
	c := newClock()
	b := newBuf(c)
	b.Ingest(fused("a4c2f1", c.Now(), 37, -122))
	c.Add(50 * time.Second)
	b.Ingest(fused("a9e3b2", c.Now(), 37, -122))
	c.Add(60 * time.Second) // a4c2f1 is 110 s old, a9e3b2 60 s
	if n := b.Prune(); n != 1 {
		t.Fatalf("Prune kept %d aircraft, want 1", n)
	}
}

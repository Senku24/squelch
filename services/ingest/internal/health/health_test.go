package health

import (
	"sync"
	"testing"
	"time"

	"github.com/squelch/squelch/services/ingest/internal/store"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func TestStates(t *testing.T) {
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	var got []string
	tr := New(func(s store.FeedStatus) { got = append(got, s.State) }, c.now)
	last := func() string { return got[len(got)-1] }

	tr.Connected("f")
	if last() != Live {
		t.Fatalf("connected: %v", got)
	}
	// High duty must last 60 s before degrading.
	for range 12 {
		c.add(5 * time.Second)
		tr.Health("f", 0.95, 10)
	}
	if last() != Live {
		t.Fatalf("degraded too early: %v", got)
	}
	c.add(5 * time.Second)
	tr.Health("f", 0.95, 10)
	if last() != Degraded {
		t.Fatalf("duty: %v", got)
	}
	c.add(5 * time.Second)
	tr.Health("f", 0.2, 20)
	if last() != Live {
		t.Fatalf("recover: %v", got)
	}
	// Forced re-squelch degrades for 60 s, then recovers.
	tr.CarrierOpen("f")
	tr.CarrierClose("f", true)
	if last() != Degraded {
		t.Fatalf("forced: %v", got)
	}
	for range 13 {
		c.add(5 * time.Second)
		tr.Health("f", 0.1, 20)
	}
	if last() != Live {
		t.Fatalf("after forced hold: %v", got)
	}
	// A carrier open over 60 s degrades without waiting for the close.
	tr.CarrierOpen("f")
	c.add(61 * time.Second)
	tr.Packet("f")
	tr.Tick()
	if last() != Degraded {
		t.Fatalf("long carrier: %v", got)
	}
	tr.CarrierClose("f", false)
	// Disconnect: offline 20 s after the last packet, emitted once.
	tr.Disconnected("f")
	n := len(got)
	c.add(15 * time.Second)
	tr.Tick()
	c.add(6 * time.Second)
	tr.Tick()
	tr.Tick()
	if last() != Offline || len(got) > n+2 {
		t.Fatalf("offline: %v", got)
	}
}

func TestRepublishAndHandover(t *testing.T) {
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	n := 0
	tr := New(func(store.FeedStatus) { n++ }, c.now)
	tr.Connected("f")
	for range 7 { // 35 s of health: one republish
		c.add(5 * time.Second)
		tr.Health("f", 0.1, 20)
	}
	if n != 2 {
		t.Fatalf("%d emissions, want connect + 1 republish", n)
	}
	// Another instance owns the feed now: no offline from us.
	tr.OwnedElsewhere = func(string) bool { return true }
	tr.Disconnected("f")
	c.add(30 * time.Second)
	tr.Tick()
	if n != 2 || tr.State("f") != "" {
		t.Fatalf("handover emitted offline (n=%d, state=%q)", n, tr.State("f"))
	}
}

func TestPacketAges(t *testing.T) {
	now := time.Unix(1000, 0)
	tr := New(func(store.FeedStatus) {}, func() time.Time { return now })
	tr.Connected("f")
	now = now.Add(7 * time.Second)
	if age := tr.PacketAges()["f"]; age != 7*time.Second {
		t.Fatalf("age = %v, want 7s", age)
	}
}

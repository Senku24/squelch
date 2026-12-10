package timeline

import "testing"

var cfg = Config{JitterMs: 200, MaxAheadMs: 1000, BacklogMs: 120000}

func TestStartsOnSegmentBoundary(t *testing.T) {
	for _, now := range []int64{10_000_000, 10_000_001, 10_001_999} {
		tl := New(cfg, now)
		if got := tl.NextPart() * PartMs; got%SegmentMs != 0 || got < now || got-now >= SegmentMs {
			t.Errorf("now %d: first part starts at %d", now, got)
		}
	}
}

func TestPlacementJitterAndContiguity(t *testing.T) {
	tl := New(cfg, 10_000_100) // starts at 10_002_000 ms = slot 500100
	tl.Open()
	slot, r := tl.Push([]byte{1}, 10_002_050)
	// first free 20 ms slot at or after arrival + 200 ms = 10_002_250 → 10_002_260
	if slot*SlotMs != 10_002_260 || r != Placed {
		t.Fatalf("first frame at %d ms (%v)", slot*SlotMs, r)
	}
	// Later frames follow contiguously no matter when they arrive (here: in a burst).
	for i := int64(1); i < 7; i++ {
		s, r := tl.Push([]byte{byte(i + 1)}, 10_002_051)
		if s != slot+i || r != Placed {
			t.Fatalf("frame %d at slot %d (%v), want %d", i, s, r, slot+i)
		}
	}
	// Nothing is due before part end + jitter.
	if parts, _ := tl.Advance(10_002_000 + PartMs + 199); len(parts) != 0 {
		t.Fatalf("published %d parts early", len(parts))
	}
	parts, skipped := tl.Advance(10_002_000 + PartMs + 200)
	if len(parts) != 1 || skipped {
		t.Fatalf("got %d parts, skipped %v", len(parts), skipped)
	}
	p := parts[0]
	if p.StartMs() != 10_002_000 || p.Index != 10_002_000/PartMs {
		t.Fatalf("part start %d", p.StartMs())
	}
	if p.Silence != 13 {
		t.Fatalf("silence %d, want 13", p.Silence)
	}
	for i, pk := range p.Packets {
		if (i < 13) != (pk == nil) {
			t.Fatalf("slot %d packet %v", i, pk)
		}
	}
	if p.Packets[13][0] != 1 || p.Packets[19][0] != 7 {
		t.Fatalf("packets out of order: %v", p.Packets[13:])
	}
}

func TestSilenceFillsGaps(t *testing.T) {
	tl := New(cfg, 0)
	parts, _ := tl.Advance(SegmentMs*3 + 200)
	if len(parts) != 15 {
		t.Fatalf("got %d parts for 3 segments of silence", len(parts))
	}
	for i, p := range parts {
		if p.Index != int64(i) || p.Silence != SlotsPerPart {
			t.Fatalf("part %d: index %d silence %d", i, p.Index, p.Silence)
		}
	}
	// msn = floor(T / 2000): parts 5..9 are segment 1.
	if parts[5].StartMs()/SegmentMs != 1 || parts[9].StartMs()/SegmentMs != 1 || parts[10].StartMs()/SegmentMs != 2 {
		t.Fatal("segment layout")
	}
}

func TestLateFrameReanchors(t *testing.T) {
	tl := New(cfg, 0)
	tl.Open()
	s0, _ := tl.Push([]byte{1}, 0) // slot 10 (200 ms)
	if s0 != 10 {
		t.Fatalf("slot %d", s0)
	}
	tl.Advance(2*PartMs + 200) // publishes slots 0..39
	// The carrier's next slot (11) is published: re-anchor at the next free slot.
	s, r := tl.Push([]byte{2}, 2*PartMs+200)
	if r != Reanchored {
		t.Fatalf("result %v", r)
	}
	if want := int64((2*PartMs + 400) / SlotMs); s != want {
		t.Fatalf("re-anchored at slot %d, want %d", s, want)
	}
	// And continues contiguously from there.
	if s2, r := tl.Push([]byte{3}, 2*PartMs+201); s2 != s+1 || r != Placed {
		t.Fatalf("next slot %d (%v)", s2, r)
	}
}

func TestNewCarrierAfterCloseDoesNotOverlap(t *testing.T) {
	tl := New(cfg, 0)
	tl.Open()
	var last int64
	for range 30 { // a burst: 30 frames from slot 10
		last, _ = tl.Push([]byte{1}, 0)
	}
	tl.Close()
	tl.Open()
	s, r := tl.Push([]byte{2}, 0) // target slot 10 is taken: first free slot
	if s != last+1 || r != Placed {
		t.Fatalf("new carrier at %d (%v), want %d", s, r, last+1)
	}
}

func TestRunawaySenderDropped(t *testing.T) {
	tl := New(cfg, 0)
	tl.Open()
	dropped := 0
	for range 200 { // 4 s of audio delivered instantly
		if _, r := tl.Push([]byte{1}, 0); r == DroppedAhead {
			dropped++
		}
	}
	if dropped == 0 || dropped > 200-50 {
		t.Fatalf("dropped %d", dropped)
	}
}

func TestBacklogSkipsAhead(t *testing.T) {
	tl := New(cfg, 0)
	parts, skipped := tl.Advance(10 * 60 * 1000) // 10 minutes stalled
	if !skipped {
		t.Fatal("expected a skip")
	}
	if first := parts[0].StartMs(); first%SegmentMs != 0 || 10*60*1000-first > cfg.BacklogMs+SegmentMs {
		t.Fatalf("resumed at %d", first)
	}
	for i := 1; i < len(parts); i++ {
		if parts[i].Index != parts[i-1].Index+1 {
			t.Fatal("parts not contiguous after skip")
		}
	}
}

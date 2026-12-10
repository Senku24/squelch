package playback

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func ms(n int) time.Duration { return time.Duration(n) * time.Millisecond }
func at(n int) time.Time     { return t0.Add(ms(n)) }

func newModel() *Model { return &Model{StartBuffer: ms(1200), ResumeBuffer: ms(400)} }

func wantEar(t *testing.T, m *Model, media time.Duration, want time.Time) {
	t.Helper()
	got, st := m.EarTime(media)
	if st != Heard || !got.Equal(want) {
		t.Fatalf("EarTime(%v) = %v (%v), want %v", media, got.Sub(t0), st, want.Sub(t0))
	}
}

// Parts arrive on time: playback starts when 1.2 s is buffered and runs at real time.
func TestStartsAfterHoldBackAndPlaysRealTime(t *testing.T) {
	m := newModel()
	base := ms(100000)
	m.Push(at(0), base, base+ms(400))
	m.Push(at(10), base+ms(400), base+ms(800))
	if _, st := m.EarTime(base); st != Pending {
		t.Fatalf("playing with 0.8 s buffered")
	}
	m.Push(at(20), base+ms(800), base+ms(1200))
	for k := 3; k < 10; k++ { // live parts every 400 ms
		m.Push(at(20+(k-2)*400), base+ms(k*400), base+ms(k*400+400))
	}
	m.Advance(at(3000))
	wantEar(t, m, base, at(20))
	wantEar(t, m, base+ms(2500), at(2520))
	if s := m.Stalls(); len(s) != 0 {
		t.Fatalf("stalls %v", s)
	}
	if _, st := m.EarTime(base - ms(20)); st != Never {
		t.Fatalf("media before the start position: %v", st)
	}
	if _, st := m.EarTime(base + ms(3500)); st != Pending {
		t.Fatalf("media not yet played: %v", st)
	}
	if w, med, ok := m.Start(); !ok || !w.Equal(at(20)) || med != base {
		t.Fatalf("start %v %v %v", w, med, ok)
	}
}

// A late part stalls playback exactly when the buffer runs dry and shifts later samples.
func TestStallShiftsLaterSamples(t *testing.T) {
	m := newModel()
	m.Push(at(0), 0, ms(1200)) // starts at t=0
	m.Advance(at(1100))
	if b := m.Buffered(); b != ms(100) {
		t.Fatalf("buffered %v", b)
	}
	m.Advance(at(1500)) // ran dry at t=1200
	if _, st := m.EarTime(ms(1200)); st != Pending {
		t.Fatal("sample after the stall resolved early")
	}
	m.Push(at(2000), ms(1200), ms(1400)) // 200 ms: below ResumeBuffer
	m.Push(at(2300), ms(1400), ms(2000)) // resumes at 2300; runs dry again at 3100
	m.Advance(at(3000))
	s := m.Stalls()
	if len(s) != 1 || !s[0].Start.Equal(at(1200)) || !s[0].End.Equal(at(2300)) || s[0].Duration() != ms(1100) {
		t.Fatalf("stalls %+v", s)
	}
	wantEar(t, m, ms(1000), at(1000))
	wantEar(t, m, ms(1300), at(2400))
}

// A missing part is played through as a gap, not a stall.
func TestGapIsPlayedThrough(t *testing.T) {
	m := newModel()
	m.Push(at(0), 0, ms(1200))
	m.Push(at(500), ms(1600), ms(2400)) // 1200..1600 never arrives
	m.Advance(at(2000))
	if m.Gaps() != 1 || len(m.Stalls()) != 0 {
		t.Fatalf("gaps %d stalls %v", m.Gaps(), m.Stalls())
	}
	wantEar(t, m, ms(1700), at(1700))
}

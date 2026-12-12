package stats

import (
	"testing"
	"time"
)

func within(t *testing.T, name string, got, want time.Duration, rel float64) {
	t.Helper()
	lo := time.Duration(float64(want) * (1 - rel))
	hi := time.Duration(float64(want) * (1 + rel))
	if got < lo || got > hi {
		t.Fatalf("%s = %v, want %v ±%.0f%%", name, got, want, rel*100)
	}
}

func TestQuantilesUniform(t *testing.T) {
	h := NewHistogram()
	for i := 1; i <= 10000; i++ {
		h.Record(time.Duration(i) * time.Millisecond)
	}
	within(t, "p50", h.Quantile(.5), 5000*time.Millisecond, 0.02)
	within(t, "p95", h.Quantile(.95), 9500*time.Millisecond, 0.02)
	within(t, "p99", h.Quantile(.99), 9900*time.Millisecond, 0.02)
	if h.Max() != 10*time.Second {
		t.Fatalf("max = %v", h.Max())
	}
	if h.Count() != 10000 {
		t.Fatalf("count = %d", h.Count())
	}
	within(t, "mean", h.Mean(), 5000500*time.Microsecond, 0.001)
}

func TestNeverUnderReports(t *testing.T) {
	h := NewHistogram()
	for i := 0; i < 99; i++ {
		h.Record(10 * time.Millisecond)
	}
	h.Record(3 * time.Second)
	if got := h.Quantile(.99); got < 10*time.Millisecond || got > 11*time.Millisecond {
		t.Fatalf("p99 = %v, want ~10ms", got)
	}
	if got := h.Quantile(.999); got != 3*time.Second {
		t.Fatalf("p999 = %v, want 3s (capped at max seen)", got)
	}
}

func TestEmptyAndClamp(t *testing.T) {
	h := NewHistogram()
	if h.Quantile(.5) != 0 || h.Mean() != 0 {
		t.Fatal("empty histogram should report 0")
	}
	h.Record(-5 * time.Second)
	if h.Quantile(.5) > time.Millisecond {
		t.Fatalf("negative sample should clamp to ~0, got %v", h.Quantile(.5))
	}
}

func TestOverflowAndMerge(t *testing.T) {
	a := NewHistogramRange(time.Millisecond, time.Second, 1.05)
	b := NewHistogramRange(time.Millisecond, time.Second, 1.05)
	a.Record(100 * time.Millisecond)
	b.Record(5 * time.Second) // overflow
	a.Merge(b)
	if a.Count() != 2 {
		t.Fatalf("count = %d", a.Count())
	}
	if a.Quantile(1) != 5*time.Second {
		t.Fatalf("max = %v", a.Quantile(1))
	}
	if a.Quantile(.99) != 5*time.Second {
		t.Fatalf("overflow p99 should report max seen, got %v", a.Quantile(.99))
	}
}

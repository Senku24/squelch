package stats

import (
	"math"
	"strings"
	"testing"
)

func TestPercentile(t *testing.T) {
	xs := []float64{5, 1, 4, 2, 3, 6, 7, 8, 9, 10}
	for p, want := range map[float64]float64{50: 5, 95: 10, 10: 1, 100: 10, 1: 1} {
		if got := Percentile(xs, p); got != want {
			t.Errorf("p%v = %v, want %v", p, got, want)
		}
	}
	if !math.IsNaN(Percentile(nil, 50)) {
		t.Error("empty sample: want NaN")
	}
	withMiss := []float64{1, 1, 1, math.Inf(1)}
	if Percentile(withMiss, 50) != 1 || !math.IsInf(Percentile(withMiss, 95), 1) {
		t.Error("+Inf should sort last")
	}
}

func TestSummarize(t *testing.T) {
	s := Summarize([]float64{1, 2, 3, math.Inf(1)})
	if s.Count != 4 || s.P50 != 2 || !math.IsInf(s.P95, 1) || s.Min != 1 || !math.IsInf(s.Max, 1) || s.Mean != 2 {
		t.Fatalf("%+v", s)
	}
}

func TestHistogramProm(t *testing.T) {
	h := NewHistogram([]float64{0.4, 1.2, 2.9, 7, math.Inf(1)}, []float64{1, 3, 6})
	if h.Count != 5 || h.Buckets[0].Count != 1 || h.Buckets[1].Count != 3 || h.Buckets[2].Count != 3 || math.Abs(h.Sum-11.5) > 1e-9 {
		t.Fatalf("%+v", h)
	}
	var b strings.Builder
	if err := h.WriteProm(&b, "air_to_ear_seconds", "Air-to-ear latency.", map[string]string{"profile": "4g"}); err != nil {
		t.Fatal(err)
	}
	want := `# HELP air_to_ear_seconds Air-to-ear latency.
# TYPE air_to_ear_seconds histogram
air_to_ear_seconds_bucket{profile="4g",le="1"} 1
air_to_ear_seconds_bucket{profile="4g",le="3"} 3
air_to_ear_seconds_bucket{profile="4g",le="6"} 3
air_to_ear_seconds_bucket{profile="4g",le="+Inf"} 5
air_to_ear_seconds_sum{profile="4g"} 11.5
air_to_ear_seconds_count{profile="4g"} 5
`
	if b.String() != want {
		t.Fatalf("got\n%s\nwant\n%s", b.String(), want)
	}
}

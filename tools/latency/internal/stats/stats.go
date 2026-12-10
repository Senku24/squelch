// Package stats summarises air-to-ear latencies: nearest-rank percentiles and the
// air_to_ear_seconds histogram (contracts/relay.md §5) in Prometheus text format.
package stats

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
)

// Percentile returns the nearest-rank p-th percentile (0 < p ≤ 100) of xs; NaN when empty.
// +Inf values (beeps never heard) sort last.
func Percentile(xs []float64, p float64) float64 {
	if len(xs) == 0 {
		return math.NaN()
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	rank := int(math.Ceil(p / 100 * float64(len(s))))
	return s[min(max(rank, 1), len(s))-1]
}

// Summary of a latency sample.
type Summary struct {
	Count int     `json:"count"`
	P50   float64 `json:"p50"`
	P95   float64 `json:"p95"`
	Min   float64 `json:"min"`
	Max   float64 `json:"max"`
	Mean  float64 `json:"mean"` // of finite values
}

// Summarize computes the summary.
func Summarize(xs []float64) Summary {
	s := Summary{Count: len(xs), P50: Percentile(xs, 50), P95: Percentile(xs, 95), Min: math.NaN(), Max: math.NaN(), Mean: math.NaN()}
	var sum float64
	n := 0
	for _, x := range xs {
		if math.IsNaN(s.Min) || x < s.Min {
			s.Min = x
		}
		if math.IsNaN(s.Max) || x > s.Max {
			s.Max = x
		}
		if !math.IsInf(x, 0) {
			sum += x
			n++
		}
	}
	if n > 0 {
		s.Mean = sum / float64(n)
	}
	return s
}

// DefaultBuckets are the histogram's upper bounds in seconds (the gates are 3 s and 6 s).
var DefaultBuckets = []float64{0.5, 1, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10, 15, 30}

// Bucket is a cumulative histogram bucket.
type Bucket struct {
	LE    float64 `json:"le"` // +Inf encodes as the string "+Inf" in Prometheus text only
	Count int     `json:"count"`
}

// Histogram is a cumulative histogram.
type Histogram struct {
	Buckets []Bucket `json:"buckets"` // finite bounds; Count is the +Inf bucket
	Sum     float64  `json:"sum"`     // of finite observations
	Count   int      `json:"count"`
}

// NewHistogram buckets xs. Infinite observations count only in the +Inf bucket.
func NewHistogram(xs []float64, bounds []float64) Histogram {
	h := Histogram{Count: len(xs)}
	for _, b := range bounds {
		n := 0
		for _, x := range xs {
			if x <= b {
				n++
			}
		}
		h.Buckets = append(h.Buckets, Bucket{LE: b, Count: n})
	}
	for _, x := range xs {
		if !math.IsInf(x, 0) {
			h.Sum += x
		}
	}
	return h
}

// WriteProm writes the histogram as a Prometheus metric family named name, with constant labels.
func (h Histogram) WriteProm(w io.Writer, name, help string, labels map[string]string) error {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lbl := func(extra string) string {
		s := ""
		for _, k := range keys {
			if s != "" {
				s += ","
			}
			s += k + "=" + strconv.Quote(labels[k])
		}
		if extra != "" {
			if s != "" {
				s += ","
			}
			s += extra
		}
		if s == "" {
			return ""
		}
		return "{" + s + "}"
	}
	if _, err := fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s histogram\n", name, help, name); err != nil {
		return err
	}
	for _, b := range h.Buckets {
		le := strconv.FormatFloat(b.LE, 'g', -1, 64)
		if _, err := fmt.Fprintf(w, "%s_bucket%s %d\n", name, lbl(`le="`+le+`"`), b.Count); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(w, "%s_bucket%s %d\n%s_sum%s %s\n%s_count%s %d\n",
		name, lbl(`le="+Inf"`), h.Count, name, lbl(""), strconv.FormatFloat(h.Sum, 'g', -1, 64), name, lbl(""), h.Count)
	return err
}

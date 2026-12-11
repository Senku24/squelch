// Package stats holds a lock-free-ish latency histogram with bounded relative error, so a load
// test can record millions of samples in constant memory and still report p50/p95/p99.
package stats

import (
	"encoding/json"
	"math"
	"sync"
	"time"
)

// Histogram records durations in log-spaced buckets. Bucket i covers
// [min*growth^i, min*growth^(i+1)); the reported value of a bucket is its upper edge, so
// percentiles are never under-reported by more than (growth-1). Samples below min land in
// bucket 0; samples above max land in the overflow bucket and are reported as Max().
type Histogram struct {
	mu       sync.Mutex
	min      float64 // seconds
	growth   float64
	logG     float64
	counts   []uint64
	overflow uint64
	n        uint64
	sum      float64
	maxSeen  float64
	minSeen  float64
}

// NewHistogram covers 100 µs to 600 s with 1% relative error (about 1,560 buckets).
func NewHistogram() *Histogram { return NewHistogramRange(100*time.Microsecond, 600*time.Second, 1.01) }

// NewHistogramRange builds a histogram over [lo, hi] with the given bucket growth factor (>1).
func NewHistogramRange(lo, hi time.Duration, growth float64) *Histogram {
	if growth <= 1 {
		growth = 1.01
	}
	minS := lo.Seconds()
	if minS <= 0 {
		minS = 1e-6
	}
	n := int(math.Ceil(math.Log(hi.Seconds()/minS)/math.Log(growth))) + 1
	return &Histogram{min: minS, growth: growth, logG: math.Log(growth), counts: make([]uint64, n), minSeen: math.Inf(1)}
}

func (h *Histogram) index(s float64) int {
	if s < h.min {
		return 0
	}
	return int(math.Log(s/h.min) / h.logG)
}

// Record adds one sample. Negative durations (clock skew between hosts) are clamped to 0.
func (h *Histogram) Record(d time.Duration) {
	s := d.Seconds()
	if s < 0 {
		s = 0
	}
	h.mu.Lock()
	i := h.index(s)
	if i >= len(h.counts) {
		h.overflow++
	} else {
		h.counts[i]++
	}
	h.n++
	h.sum += s
	if s > h.maxSeen {
		h.maxSeen = s
	}
	if s < h.minSeen {
		h.minSeen = s
	}
	h.mu.Unlock()
}

// Merge adds other's samples into h. Both must share the same range and growth.
func (h *Histogram) Merge(o *Histogram) {
	o.mu.Lock()
	counts := append([]uint64(nil), o.counts...)
	of, n, sum, mx, mn := o.overflow, o.n, o.sum, o.maxSeen, o.minSeen
	o.mu.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range counts {
		if i < len(h.counts) {
			h.counts[i] += counts[i]
		}
	}
	h.overflow += of
	h.n += n
	h.sum += sum
	if mx > h.maxSeen {
		h.maxSeen = mx
	}
	if mn < h.minSeen {
		h.minSeen = mn
	}
}

// Count is the number of samples.
func (h *Histogram) Count() uint64 { h.mu.Lock(); defer h.mu.Unlock(); return h.n }

// Quantile returns the q-quantile (0..1) as a duration. Zero samples return 0.
func (h *Histogram) Quantile(q float64) time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.n == 0 {
		return 0
	}
	if q <= 0 {
		return secs(h.minSeen)
	}
	if q >= 1 {
		return secs(h.maxSeen)
	}
	rank := uint64(math.Ceil(q * float64(h.n)))
	if rank == 0 {
		rank = 1
	}
	var acc uint64
	for i, c := range h.counts {
		acc += c
		if acc >= rank {
			upper := h.min * math.Pow(h.growth, float64(i+1))
			return secs(math.Min(upper, h.maxSeen))
		}
	}
	return secs(h.maxSeen)
}

// Mean is the arithmetic mean.
func (h *Histogram) Mean() time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.n == 0 {
		return 0
	}
	return secs(h.sum / float64(h.n))
}

// Max is the largest sample.
func (h *Histogram) Max() time.Duration { h.mu.Lock(); defer h.mu.Unlock(); return secs(h.maxSeen) }

func secs(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }

// Summary is the JSON form used in reports (milliseconds).
type Summary struct {
	Count  uint64  `json:"count"`
	MeanMS float64 `json:"mean_ms"`
	P50MS  float64 `json:"p50_ms"`
	P95MS  float64 `json:"p95_ms"`
	P99MS  float64 `json:"p99_ms"`
	P999MS float64 `json:"p999_ms"`
	MaxMS  float64 `json:"max_ms"`
}

// Summarize snapshots the histogram.
func (h *Histogram) Summarize() Summary {
	ms := func(d time.Duration) float64 { return math.Round(float64(d)/float64(time.Millisecond)*100) / 100 }
	return Summary{
		Count: h.Count(), MeanMS: ms(h.Mean()), P50MS: ms(h.Quantile(.5)), P95MS: ms(h.Quantile(.95)),
		P99MS: ms(h.Quantile(.99)), P999MS: ms(h.Quantile(.999)), MaxMS: ms(h.Max()),
	}
}

// MarshalJSON emits the summary.
func (h *Histogram) MarshalJSON() ([]byte, error) { return json.Marshal(h.Summarize()) }

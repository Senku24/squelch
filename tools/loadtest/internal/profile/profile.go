// Package profile defines arrival-rate profiles (piecewise-linear requests per second over
// time) and an open-loop arrival generator. Open loop means the next request is scheduled
// from the profile, never from when the previous response came back, so a slow server cannot
// slow the offered load down (no coordinated omission). Latency is measured from each
// request's intended start time.
package profile

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Point is the target rate (per second) at an offset from the start of the run.
type Point struct {
	At   time.Duration
	Rate float64
}

// Profile is a piecewise-linear rate curve. The rate is interpolated between points and the
// run ends at the last point.
type Profile []Point

// Parse reads "0s:50,30s:5000,5m:5000,6m:50" (offset:rate pairs). Offsets must increase.
func Parse(s string) (Profile, error) {
	var p Profile
	for _, part := range strings.Split(strings.TrimSpace(s), ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		at, rate, ok := strings.Cut(part, ":")
		if !ok {
			return nil, fmt.Errorf("profile: %q is not offset:rate", part)
		}
		d, err := time.ParseDuration(at)
		if err != nil {
			return nil, fmt.Errorf("profile: offset %q: %w", at, err)
		}
		r, err := strconv.ParseFloat(rate, 64)
		if err != nil || r < 0 || math.IsInf(r, 0) || math.IsNaN(r) {
			return nil, fmt.Errorf("profile: rate %q must be a non-negative number", rate)
		}
		p = append(p, Point{At: d, Rate: r})
	}
	return p, p.Validate()
}

// Validate checks ordering and length.
func (p Profile) Validate() error {
	if len(p) < 2 {
		return fmt.Errorf("profile: need at least two points")
	}
	if p[0].At != 0 {
		return fmt.Errorf("profile: first point must be at 0s")
	}
	if !sort.SliceIsSorted(p, func(i, j int) bool { return p[i].At < p[j].At }) {
		return fmt.Errorf("profile: offsets must increase")
	}
	for i := 1; i < len(p); i++ {
		if p[i].At == p[i-1].At {
			return fmt.Errorf("profile: duplicate offset %v", p[i].At)
		}
	}
	return nil
}

// Push is the push-notification spike: base rate for warm-up, a 30 s climb to mult x base
// (an incident push lands on every subscriber at once), a hold, a slow decay as listeners
// drift off, then base again. With mult=100 this is the C8 "100x listeners" shape.
func Push(base, mult float64, hold time.Duration) Profile {
	if hold <= 0 {
		hold = 3 * time.Minute
	}
	peak := base * mult
	return Profile{
		{0, base},
		{60 * time.Second, base},
		{90 * time.Second, peak},
		{90*time.Second + hold, peak},
		{90*time.Second + hold + 4*time.Minute, base * math.Max(1, mult/10)},
		{90*time.Second + hold + 6*time.Minute, base},
	}
}

// Constant runs at rate for d.
func Constant(rate float64, d time.Duration) Profile { return Profile{{0, rate}, {d, rate}} }

// Duration is the run length.
func (p Profile) Duration() time.Duration { return p[len(p)-1].At }

// Peak is the highest rate in the profile.
func (p Profile) Peak() float64 {
	m := 0.0
	for _, pt := range p {
		m = math.Max(m, pt.Rate)
	}
	return m
}

// RateAt interpolates the rate at t.
func (p Profile) RateAt(t time.Duration) float64 {
	if t <= 0 {
		return p[0].Rate
	}
	for i := 1; i < len(p); i++ {
		if t <= p[i].At {
			a, b := p[i-1], p[i]
			f := float64(t-a.At) / float64(b.At-a.At)
			return a.Rate + f*(b.Rate-a.Rate)
		}
	}
	return p[len(p)-1].Rate
}

// Total is the expected number of arrivals over the whole profile.
func (p Profile) Total() float64 {
	total := 0.0
	for i := 1; i < len(p); i++ {
		total += (p[i-1].Rate + p[i].Rate) / 2 * (p[i].At - p[i-1].At).Seconds()
	}
	return total
}

// TimeOf returns the offset at which the cumulative expected arrivals reach a; ok is false if
// a exceeds the profile's total.
func (p Profile) TimeOf(a float64) (time.Duration, bool) {
	if a < 0 {
		return 0, true
	}
	for i := 1; i < len(p); i++ {
		r0, r1 := p[i-1].Rate, p[i].Rate
		L := (p[i].At - p[i-1].At).Seconds()
		area := (r0 + r1) / 2 * L
		if a > area {
			a -= area
			continue
		}
		var tau float64
		s := (r1 - r0) / L
		switch {
		case math.Abs(s) < 1e-12:
			if r0 == 0 {
				tau = 0
			} else {
				tau = a / r0
			}
		default:
			disc := r0*r0 + 2*s*a
			if disc < 0 {
				disc = 0
			}
			tau = (-r0 + math.Sqrt(disc)) / s
		}
		tau = math.Max(0, math.Min(L, tau))
		return p[i-1].At + time.Duration(tau*float64(time.Second)), true
	}
	return 0, false
}

// Arrivals yields intended arrival offsets in order.
type Arrivals struct {
	p       Profile
	poisson bool
	rng     *rand.Rand
	cum     float64
	k       int
}

// NewArrivals returns a generator. Uniform spacing (poisson=false) is deterministic; Poisson
// uses time rescaling of a unit-rate Poisson process, which matches real independent
// listeners better.
func NewArrivals(p Profile, poisson bool, seed uint64) *Arrivals {
	return &Arrivals{p: p, poisson: poisson, rng: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))}
}

// Next returns the next arrival offset, or false when the profile is exhausted.
func (a *Arrivals) Next() (time.Duration, bool) {
	if a.poisson {
		a.cum += a.rng.ExpFloat64()
	} else {
		a.k++
		a.cum = float64(a.k) - 0.5 // centre each arrival in its unit of area
	}
	return a.p.TimeOf(a.cum)
}

// Source yields intended arrival offsets in order; false ends the run.
type Source interface {
	Next() (time.Duration, bool)
}

// Drive fires fn(k, intended) for every arrival k (0-based), in its own goroutine, at its intended wall time
// relative to start. It never waits for fn to finish. maxInFlight bounds concurrency: when
// the bound is hit the arrival is reported to onSaturated instead of being delayed (delaying
// it would hide server slowness). Drive returns when the profile ends or ctx is done and
// every fired callback has returned.
func Drive(ctx context.Context, start time.Time, arr Source, maxInFlight int, fn func(k int, intended time.Time), onSaturated func(k int, intended time.Time)) {
	sem := make(chan struct{}, maxInFlight)
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	defer func() { // wait for in-flight callbacks
		for i := 0; i < maxInFlight; i++ {
			sem <- struct{}{}
		}
	}()
	for k := 0; ; k++ {
		off, ok := arr.Next()
		if !ok {
			return
		}
		intended := start.Add(off)
		if wait := time.Until(intended); wait > 200*time.Microsecond {
			timer.Reset(wait)
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
		} else if ctx.Err() != nil {
			return
		}
		select {
		case sem <- struct{}{}:
			go func(k int) {
				defer func() { <-sem }()
				fn(k, intended)
			}(k)
		default:
			if onSaturated != nil {
				onSaturated(k, intended)
			}
		}
	}
}

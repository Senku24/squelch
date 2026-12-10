package adsblol

import (
	"sync"
	"time"
)

// State is the circuit breaker state.
type State int

const (
	Closed   State = iota // requests flow
	HalfOpen              // one probe allowed
	Open                  // requests skipped until the cooldown ends
)

func (s State) String() string { return [...]string{"closed", "half_open", "open"}[s] }

// Breaker trips after Threshold consecutive failures and stays open for a cooldown that doubles
// on each failed probe (Base up to Max). A successful probe closes it. Trip forces it open for a
// server-chosen duration (429 Retry-After).
type Breaker struct {
	Threshold int
	Base, Max time.Duration

	mu       sync.Mutex
	state    State
	failures int
	cooldown time.Duration
	until    time.Time
	probing  bool
}

// NewBreaker returns a closed breaker.
func NewBreaker(threshold int, base, max time.Duration) *Breaker {
	return &Breaker{Threshold: threshold, Base: base, Max: max}
}

// Allow reports whether a request may go out now. In half-open it admits one probe at a time.
func (b *Breaker) Allow(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.state == Open && !now.Before(b.until) {
		b.state = HalfOpen
	}
	switch b.state {
	case Closed:
		return true
	case HalfOpen:
		if b.probing {
			return false
		}
		b.probing = true
		return true
	}
	return false
}

// Success records a good response.
func (b *Breaker) Success() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.state, b.failures, b.cooldown, b.probing = Closed, 0, 0, false
}

// Failure records an error or 5xx.
func (b *Breaker) Failure(now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures++
	switch {
	case b.state == HalfOpen:
		b.cooldown = min(b.cooldown*2, b.Max)
		b.open(now, b.cooldown)
	case b.failures >= b.Threshold:
		b.cooldown = b.Base
		b.open(now, b.cooldown)
	}
}

// Trip opens the breaker for at least d (rate limited).
func (b *Breaker) Trip(now time.Time, d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cooldown == 0 {
		b.cooldown = b.Base
	}
	b.open(now, max(d, b.Base))
}

func (b *Breaker) open(now time.Time, d time.Duration) {
	b.state, b.until, b.probing = Open, now.Add(d), false
}

// State returns the current state (Open becomes HalfOpen once the cooldown has passed).
func (b *Breaker) State(now time.Time) State {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.state == Open && !now.Before(b.until) {
		return HalfOpen
	}
	return b.state
}

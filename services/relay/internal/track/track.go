// Package track stores one codec variant's published parts in memory (contracts/relay.md §3:
// 120 s per feed) and lets HTTP handlers block until a part is published.
package track

import (
	"context"
	"sync"
	"time"
)

// PartsPerSegment is the fixed segment layout (2 s / 400 ms).
const PartsPerSegment = 5

// Part is one published part: a self-contained fMP4 fragment.
type Part struct {
	Index int64 // global part index (nominal start ms / 400)
	Start int64 // media start, track ticks
	Dur   int64 // duration, track ticks
	Data  []byte
}

// Track holds a contiguous run of parts [first, last].
type Track struct {
	Timescale int64
	Init      []byte

	mu      sync.RWMutex
	ring    []Part
	first   int64
	last    int64
	closed  bool
	changed chan struct{}
}

// New returns an empty track that keeps up to capacity parts.
func New(timescale int64, init []byte, capacity int) *Track {
	return &Track{Timescale: timescale, Init: init, ring: make([]Part, capacity), first: -1, last: -1, changed: make(chan struct{})}
}

func (t *Track) notify() {
	close(t.changed)
	t.changed = make(chan struct{})
}

// Publish appends p. A part that does not follow the last one starts a new run (discontinuity).
func (t *Track) Publish(p Part) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return
	}
	if t.last < 0 || p.Index != t.last+1 {
		t.first = p.Index
	}
	t.last = p.Index
	t.ring[p.Index%int64(len(t.ring))] = p
	if t.last-t.first >= int64(len(t.ring)) {
		t.first = t.last - int64(len(t.ring)) + 1
	}
	t.notify()
}

// Reset drops every part (the variant is unavailable until new parts arrive).
func (t *Track) Reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.first, t.last = -1, -1
	clear(t.ring)
	t.notify()
}

// Close drops every part and wakes all waiters for good (feed removed).
func (t *Track) Close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	t.first, t.last = -1, -1
	clear(t.ring)
	t.notify()
}

// Range is the stored run; ok is false when empty.
func (t *Track) Range() (first, last int64, ok bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.first, t.last, t.last >= 0
}

// Part returns part i if stored.
func (t *Track) Part(i int64) (Part, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.partLocked(i)
}

func (t *Track) partLocked(i int64) (Part, bool) {
	if t.last < 0 || i < t.first || i > t.last {
		return Part{}, false
	}
	return t.ring[i%int64(len(t.ring))], true
}

// Parts returns parts [from, to] if all are stored.
func (t *Track) Parts(from, to int64) ([]Part, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.last < 0 || from < t.first || to > t.last || from > to {
		return nil, false
	}
	out := make([]Part, 0, to-from+1)
	for i := from; i <= to; i++ {
		p, _ := t.partLocked(i)
		out = append(out, p)
	}
	return out, true
}

// Segment returns the concatenated fragments of segment msn, if complete and stored.
func (t *Track) Segment(msn int64) ([]byte, bool) {
	parts, ok := t.Parts(msn*PartsPerSegment, msn*PartsPerSegment+PartsPerSegment-1)
	if !ok {
		return nil, false
	}
	n := 0
	for _, p := range parts {
		n += len(p.Data)
	}
	b := make([]byte, 0, n)
	for _, p := range parts {
		b = append(b, p.Data...)
	}
	return b, true
}

// Wait blocks until ready(first, last, ok) is true, the track closes, ctx ends or timeout
// passes. It reports whether ready became true.
func (t *Track) Wait(ctx context.Context, timeout time.Duration, ready func(first, last int64, ok bool) bool) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		t.mu.RLock()
		done, closed, ch := ready(t.first, t.last, t.last >= 0), t.closed, t.changed
		t.mu.RUnlock()
		if done {
			return true
		}
		if closed {
			return false
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return false
		case <-timer.C:
			return false
		}
	}
}

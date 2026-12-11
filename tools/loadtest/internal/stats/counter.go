package stats

import (
	"sort"
	"sync"
)

// Counter is a concurrency-safe map of named counts (status codes, error kinds, message types).
type Counter struct {
	mu sync.Mutex
	m  map[string]uint64
}

// NewCounter returns an empty counter.
func NewCounter() *Counter { return &Counter{m: map[string]uint64{}} }

// Add increments key by n.
func (c *Counter) Add(key string, n uint64) {
	c.mu.Lock()
	c.m[key] += n
	c.mu.Unlock()
}

// Inc increments key by one.
func (c *Counter) Inc(key string) { c.Add(key, 1) }

// Get returns one count.
func (c *Counter) Get(key string) uint64 { c.mu.Lock(); defer c.mu.Unlock(); return c.m[key] }

// Snapshot copies the map.
func (c *Counter) Snapshot() map[string]uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]uint64, len(c.m))
	for k, v := range c.m {
		out[k] = v
	}
	return out
}

// Total sums all keys.
func (c *Counter) Total() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	var t uint64
	for _, v := range c.m {
		t += v
	}
	return t
}

// Keys returns the keys sorted.
func (c *Counter) Keys() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	ks := make([]string, 0, len(c.m))
	for k := range c.m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

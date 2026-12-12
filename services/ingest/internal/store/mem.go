package store

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/squelch/squelch/packages/edgekit/backfill"
)

// Mem is an in-memory Store for tests and local runs without Postgres.
type Mem struct {
	mu            sync.Mutex
	Receivers     map[string]Receiver // by fingerprint
	FeedsByRecv   map[string][]Feed
	Transmissions map[string]Transmission
	Status        map[string]FeedStatus
	StatusHistory []FeedStatus
	Seen          map[string]time.Time
	Blocked       map[string]bool
}

// NewMem returns an empty Mem.
func NewMem() *Mem {
	return &Mem{Receivers: map[string]Receiver{}, FeedsByRecv: map[string][]Feed{}, Transmissions: map[string]Transmission{},
		Status: map[string]FeedStatus{}, Seen: map[string]time.Time{}, Blocked: map[string]bool{}}
}

func (m *Mem) ReceiverByFingerprint(_ context.Context, fp string) (Receiver, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.Receivers[fp]
	if !ok {
		return r, ErrNotFound
	}
	return r, nil
}

func (m *Mem) Feeds(_ context.Context, id string) ([]Feed, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Feed(nil), m.FeedsByRecv[id]...), nil
}

func (m *Mem) Coverage(_ context.Context, feedID string, fromMs, toMs int64) ([]backfill.Range, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []backfill.Range
	for _, t := range m.Transmissions {
		rg := backfill.Range{From: t.StartMs + t.ClockOffsetMs, To: t.EndMs + t.ClockOffsetMs}
		if t.FeedID == feedID && rg.From < toMs && rg.To > fromMs {
			out = append(out, rg)
		}
	}
	return out, nil
}

func (m *Mem) InsertTransmission(_ context.Context, t Transmission) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.Transmissions[t.ID]; ok {
		return false, nil
	}
	m.Transmissions[t.ID] = t
	return true, nil
}

func (m *Mem) UpsertFeedStatus(_ context.Context, s FeedStatus) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Status[s.FeedID] = s
	m.StatusHistory = append(m.StatusHistory, s)
	return nil
}

func (m *Mem) TouchReceiver(_ context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Seen[id] = at
	return nil
}

func (m *Mem) BlockedICAO(context.Context) (map[string]bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]bool{}
	for k, v := range m.Blocked {
		out[k] = v
	}
	return out, nil
}

func (m *Mem) Ping(context.Context) error { return nil }

// List returns transmissions of a feed ordered by start.
func (m *Mem) List(feedID string) []Transmission {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Transmission
	for _, t := range m.Transmissions {
		if t.FeedID == feedID {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartMs < out[j].StartMs })
	return out
}

// State returns a feed's current status.
func (m *Mem) State(feedID string) (FeedStatus, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.Status[feedID]
	return s, ok
}

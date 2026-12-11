// Package fake is an in-memory notifier store and producer with the same idempotence semantics
// as the Postgres store (fan-out decisions, daily cap, ledger, scheduled pushes). Tests only.
package fake

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/squelch/squelch/services/notifier/internal/policy"
	"github.com/squelch/squelch/services/notifier/internal/store"
)

// User is a test user.
type User struct {
	Market  string
	Premium bool
	Deleted bool
	Subs    []policy.Sub
	Pref    store.Pref
	Devices []policy.Device
}

// Store is the in-memory store.
type Store struct {
	mu        sync.Mutex
	Events    map[string]store.EventState
	Users     map[string]*User
	Flag      *int
	Fanout    map[[2]string]string // (event,user) -> outcome
	Daily     map[string]int       // user|day -> count
	Ledger    map[[2]string]bool
	Ents      map[string]store.Entitlement
	Scheduled map[string]*Row // id -> row
	Deleted   []string        // deleted tokens
}

// Row is a scheduled_push row.
type Row struct {
	store.Scheduled
	Sent, Cancelled bool
	Reason          string
	Enqueued        bool
}

// New returns an empty store.
func New() *Store {
	return &Store{Events: map[string]store.EventState{}, Users: map[string]*User{}, Fanout: map[[2]string]string{},
		Daily: map[string]int{}, Ledger: map[[2]string]bool{}, Ents: map[string]store.Entitlement{}, Scheduled: map[string]*Row{}}
}

func (s *Store) EventState(_ context.Context, id string) (store.EventState, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.Events[id]
	return e, ok, nil
}

func (s *Store) Candidates(_ context.Context, ev policy.Event) ([]store.Candidate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.Candidate
	for id, u := range s.Users {
		if u.Deleted {
			continue
		}
		c := store.Candidate{UserID: id, Market: u.Market, Premium: u.Premium}
		for _, sub := range u.Subs {
			if sub.Matches(ev) {
				c.Subs = append(c.Subs, sub)
			}
		}
		if len(c.Subs) > 0 {
			out = append(out, c)
		}
	}
	return out, nil
}

func (s *Store) Targets(_ context.Context, market map[string]string) (map[string]*store.Target, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]*store.Target{}
	for id, m := range market {
		u := s.Users[id]
		t := &store.Target{Market: m, Zone: policy.UserZone("", nil, m)}
		if u != nil {
			t.Pref = u.Pref
			t.Zone = policy.UserZone(u.Pref.TZ, nil, m)
			t.Devices = append([]policy.Device(nil), u.Devices...)
		}
		out[id] = t
	}
	return out, nil
}

func (s *Store) FlagInt(context.Context, string) (int, bool, error) {
	if s.Flag == nil {
		return 0, false, nil
	}
	return *s.Flag, true, nil
}

func (s *Store) Decide(_ context.Context, eventID, userID string, day time.Time, cap int, quiet bool) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := [2]string{eventID, userID}
	if o, ok := s.Fanout[k]; ok {
		if o == store.DecisionPending {
			return store.DecisionRequeue, nil
		}
		return store.DecisionDedupe, nil
	}
	if quiet {
		s.Fanout[k] = store.DecisionQuiet
		return store.DecisionQuiet, nil
	}
	dk := userID + "|" + day.Format("2006-01-02")
	if s.Daily[dk] >= cap {
		s.Fanout[k] = store.DecisionCap
		return store.DecisionCap, nil
	}
	s.Daily[dk]++
	s.Fanout[k] = store.DecisionPending
	return store.DecisionPending, nil
}

func (s *Store) MarkQueued(_ context.Context, eventID string, users []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range users {
		if k := [2]string{eventID, u}; s.Fanout[k] == store.DecisionPending {
			s.Fanout[k] = "queued"
		}
	}
	return nil
}

func (s *Store) UserMarket(_ context.Context, id string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.Users[id]
	if u == nil || u.Deleted {
		return "", false, nil
	}
	return u.Market, true, nil
}

func (s *Store) LedgerInsert(_ context.Context, eventID, userID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := [2]string{eventID, userID}
	if s.Ledger[k] {
		return false, nil
	}
	s.Ledger[k] = true
	return true, nil
}

func (s *Store) ClaimScheduled(_ context.Context, id, userID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.Scheduled[id]
	if r == nil || r.UserID != userID || r.Sent || r.Cancelled {
		return false, nil
	}
	r.Sent = true
	return true, nil
}

func (s *Store) DeleteToken(_ context.Context, userID, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u := s.Users[userID]; u != nil {
		for i, d := range u.Devices {
			if d.Token == token {
				u.Devices = append(u.Devices[:i], u.Devices[i+1:]...)
				break
			}
		}
	}
	s.Deleted = append(s.Deleted, token)
	return nil
}

func (s *Store) CurrentEntitlement(_ context.Context, userID string) (store.Entitlement, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.Ents[userID]
	return e, ok, nil
}

func (s *Store) ScheduleTrialReminder(_ context.Context, userID string, e store.Entitlement, due time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.Scheduled {
		if r.UserID == userID && r.Ref != e.ID && !r.Sent && !r.Cancelled {
			r.Cancelled, r.Reason = true, "superseded"
		}
	}
	for _, r := range s.Scheduled {
		if r.UserID == userID && r.Ref == e.ID {
			if r.Sent || (!r.Cancelled && r.TrialEndsAt.Equal(*e.TrialEndsAt) && r.Product == e.Product) {
				return false, nil
			}
			r.Cancelled, r.Reason, r.DueAt, r.TrialEndsAt, r.Product, r.Enqueued = false, "", due, e.TrialEndsAt, e.Product, false
			return true, nil
		}
	}
	id := fmt.Sprintf("sp-%d", len(s.Scheduled)+1)
	u := s.Users[userID]
	m := "US"
	if u != nil {
		m = u.Market
	}
	s.Scheduled[id] = &Row{Scheduled: store.Scheduled{ID: id, UserID: userID, Kind: "trial_reminder", Ref: e.ID,
		DueAt: due, TrialEndsAt: e.TrialEndsAt, Product: e.Product, Market: m}}
	return true, nil
}

func (s *Store) CancelTrialReminders(_ context.Context, userID, reason string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	for _, r := range s.Scheduled {
		if r.UserID == userID && !r.Sent && !r.Cancelled {
			r.Cancelled, r.Reason = true, reason
			n++
		}
	}
	return n, nil
}

// NowFn is the clock DueScheduled compares against (set by tests).
var NowFn = time.Now

func (s *Store) DueScheduled(_ context.Context, limit int) ([]store.Scheduled, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.Scheduled
	for _, r := range s.Scheduled {
		if !r.Sent && !r.Cancelled && !r.Enqueued && !r.DueAt.After(NowFn()) {
			sc := r.Scheduled
			if u := s.Users[r.UserID]; u != nil {
				sc.Deleted = u.Deleted
			}
			out = append(out, sc)
		}
	}
	return out, nil
}

func (s *Store) DeferScheduled(_ context.Context, id string, until time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Scheduled[id].DueAt = until
	return nil
}

func (s *Store) MarkEnqueued(_ context.Context, ids []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		s.Scheduled[id].Enqueued = true
	}
	return nil
}

func (s *Store) CancelScheduled(_ context.Context, id, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.Scheduled[id]; r != nil && !r.Sent && !r.Cancelled {
		r.Cancelled, r.Reason = true, reason
	}
	return nil
}

// Producer captures produced records.
type Producer struct {
	mu   sync.Mutex
	Recs []*kgo.Record
	Err  error
}

func (p *Producer) Produce(_ context.Context, recs ...*kgo.Record) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.Err != nil {
		return p.Err
	}
	for _, r := range recs {
		c := *r
		c.Timestamp = time.Now()
		p.Recs = append(p.Recs, &c)
	}
	return nil
}

// Take returns and clears the captured records.
func (p *Producer) Take() []*kgo.Record {
	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.Recs
	p.Recs = nil
	return r
}

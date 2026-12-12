// Package fanout turns events.confirmed into push.requests: it matches alert subscriptions,
// applies the tier, hijack and banter rules, quiet hours and the per-user daily cap, records one
// decision per (event, user) and produces one request per user (docs/BUSINESS_LOGIC.md §3.3).
package fanout

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/notifier/internal/bus"
	"github.com/squelch/squelch/services/notifier/internal/metrics"
	"github.com/squelch/squelch/services/notifier/internal/policy"
	"github.com/squelch/squelch/services/notifier/internal/store"
)

// Store is the database the fan-out needs.
type Store interface {
	EventState(ctx context.Context, id string) (store.EventState, bool, error)
	Candidates(ctx context.Context, ev policy.Event) ([]store.Candidate, error)
	Targets(ctx context.Context, market map[string]string) (map[string]*store.Target, error)
	FlagInt(ctx context.Context, key string) (int, bool, error)
	Decide(ctx context.Context, eventID, userID string, localDay time.Time, dailyCap int, quiet bool) (string, error)
	MarkQueued(ctx context.Context, eventID string, userIDs []string) error
}

// Producer writes push.requests.
type Producer interface {
	Produce(ctx context.Context, recs ...*kgo.Record) error
}

// Fanout is the events.confirmed handler.
type Fanout struct {
	Store       Store
	Producer    Producer
	PushTopic   string
	Scheme      string        // deep link scheme
	MaxEventAge time.Duration // older published events are never pushed (replays, catch-up)
	DefaultCap  int           // when flag daily_push_cap is missing
	Log         *slog.Logger
	Now         func() time.Time

	mu      sync.Mutex
	cap     int
	capRead time.Time
}

// UserHash is the log-safe identity of a user (same as the API's: never log raw ids or emails).
func UserHash(userID string) string {
	h := sha256.Sum256([]byte(userID))
	return hex.EncodeToString(h[:8])
}

func (f *Fanout) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}

// dailyCap reads flag daily_push_cap at most once a minute.
func (f *Fanout) dailyCap(ctx context.Context) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.capRead.IsZero() && f.now().Sub(f.capRead) < time.Minute {
		return f.cap
	}
	n, ok, err := f.Store.FlagInt(ctx, "daily_push_cap")
	switch {
	case err != nil && !f.capRead.IsZero():
		return f.cap // keep the last value while the database hiccups
	case err != nil || !ok || n < 0:
		n = f.DefaultCap
	}
	f.cap, f.capRead = n, f.now()
	return n
}

func dbErr(err error) error {
	if store.IsPermanent(err) {
		return bus.Permanent(err)
	}
	return err
}

// Handle processes one events.confirmed record.
func (f *Fanout) Handle(ctx context.Context, r *kgo.Record) error {
	var in contracts.TopicEventConfirmed
	if err := json.Unmarshal(r.Value, &in); err != nil {
		metrics.PushFanout.WithLabelValues("invalid").Inc()
		return bus.Permanent(fmt.Errorf("events.confirmed: %w", err))
	}
	if in.Id == nil {
		metrics.PushFanout.WithLabelValues("invalid").Inc()
		return bus.Permanent(errors.New("events.confirmed: id missing"))
	}
	ev := toEvent(in)
	log := f.Log.With("event_id", ev.ID, "type", ev.Type, "severity", ev.Severity)
	now := f.now()

	// Only published events are pushed (BACKEND §4 push storm), and only fresh ones: a replay
	// of last week's topic must not wake anyone up.
	if in.Status == nil || *in.Status != "published" {
		metrics.PushFanout.WithLabelValues("not_published").Inc()
		return nil
	}
	if in.PublishedAt != nil && now.Sub(*in.PublishedAt) > f.MaxEventAge {
		metrics.PushFanout.WithLabelValues("stale").Inc()
		return nil
	}
	st, found, err := f.Store.EventState(ctx, ev.ID)
	if err != nil {
		return dbErr(err)
	}
	switch {
	case !found:
		metrics.PushFanout.WithLabelValues("unknown_event").Inc()
		log.Warn("event not in database; not pushed")
		return nil
	case st.Status != "published":
		metrics.PushFanout.WithLabelValues("not_published").Inc()
		return nil
	case st.FeedLegal != nil && *st.FeedLegal != "live":
		// pending_legal (Canada before sign-off) and killed feeds are invisible: never push them.
		metrics.PushFanout.WithLabelValues("feed_not_live").Inc()
		return nil
	case st.Blocked:
		// Privacy: an event about a blocked (LADD / owner-requested) aircraft is never pushed.
		metrics.PushFanout.WithLabelValues("blocked").Inc()
		return nil
	case st.PublishedAt != nil && now.Sub(*st.PublishedAt) > f.MaxEventAge:
		metrics.PushFanout.WithLabelValues("stale").Inc()
		return nil
	case ev.Type == "hijack":
		metrics.PushSuppressed.WithLabelValues(policy.ReasonHijack).Inc()
		return nil
	}

	cands, err := f.Store.Candidates(ctx, ev)
	if err != nil {
		return dbErr(err)
	}
	market := map[string]string{}
	for _, c := range cands {
		if ok, reason := policy.Eligible(ev, c.Subs, c.Premium); ok {
			market[c.UserID] = c.Market
		} else {
			metrics.PushSuppressed.WithLabelValues(reason).Inc()
		}
	}
	if len(market) == 0 {
		metrics.PushFanout.WithLabelValues("no_match").Inc()
		return nil
	}
	targets, err := f.Store.Targets(ctx, market)
	if err != nil {
		return dbErr(err)
	}
	flagCap := f.dailyCap(ctx)
	req := contracts.TopicPushRequest{
		SchemaVersion: 1, EventID: ev.ID, Title: policy.EventTitle(ev), Body: policy.EventBody(ev),
		DeepLink: policy.EventLink(f.Scheme, ev.ID), Kind: ptr("event"), Severity: ptr(ev.Severity),
	}
	var recs []*kgo.Record
	var users []string
	requeued := 0
	for uid := range market {
		t := targets[uid]
		if t == nil || len(t.Devices) == 0 {
			metrics.PushSuppressed.WithLabelValues("no_token").Inc()
			continue
		}
		dailyCap := flagCap
		if t.Pref.DailyCap != nil {
			dailyCap = *t.Pref.DailyCap
		}
		quiet := len(policy.Deliverable(t.Devices, now)) == 0
		decision, err := f.Store.Decide(ctx, ev.ID, uid, policy.LocalDay(now, t.Zone), dailyCap, quiet)
		if err != nil {
			return dbErr(err) // earlier users are recorded; the retry sees them as requeue/dedupe
		}
		switch decision {
		case store.DecisionPending, store.DecisionRequeue:
			if decision == store.DecisionRequeue {
				requeued++
			}
			req.UserID = uid
			b, err := json.Marshal(req)
			if err != nil {
				return bus.Permanent(err)
			}
			recs = append(recs, &kgo.Record{Topic: f.PushTopic, Key: []byte(uid), Value: b, Headers: bus.TraceHeader(r)})
			users = append(users, uid)
		case store.DecisionDedupe:
			metrics.PushSuppressed.WithLabelValues("dedupe").Inc()
		case store.DecisionCap:
			metrics.PushSuppressed.WithLabelValues("cap").Inc()
			log.Debug("daily cap reached", "user_hash", UserHash(uid), "cap", dailyCap)
		case store.DecisionQuiet:
			metrics.PushSuppressed.WithLabelValues("quiet_hours").Inc()
		}
	}
	for i := 0; i < len(recs); i += 1000 {
		if err := f.Producer.Produce(ctx, recs[i:min(i+1000, len(recs))]...); err != nil {
			return err // transient: decisions stay 'pending', the retry re-produces them
		}
	}
	if err := f.Store.MarkQueued(ctx, ev.ID, users); err != nil {
		log.Warn("mark queued failed; a replay re-produces (the sender ledger dedupes)", "err", err)
	}
	metrics.PushFanout.WithLabelValues("matched").Add(float64(len(users) - requeued))
	metrics.PushFanout.WithLabelValues("requeued").Add(float64(requeued))
	log.Info("fan-out", "candidates", len(cands), "eligible", len(market), "queued", len(users), "requeued", requeued)
	return nil
}

func toEvent(e contracts.Event) policy.Event {
	ev := policy.Event{ID: e.Id.String()}
	if e.Type != nil {
		ev.Type = string(*e.Type)
	}
	if e.Severity != nil {
		ev.Severity = string(*e.Severity)
	}
	if e.Title != nil {
		ev.Title = *e.Title
	}
	if e.Summary != nil {
		ev.Summary = *e.Summary
	}
	if e.AirportIcao != nil {
		ev.AirportICAO = *e.AirportIcao
	}
	if e.FeedId != nil {
		ev.FeedID = e.FeedId.String()
	}
	if e.Icao24 != nil {
		ev.Icao24 = *e.Icao24
	}
	return ev
}

func ptr[T any](v T) *T { return &v }

// Package trial schedules the day-5 trial reminder (docs/BUSINESS_LOGIC.md §6.5-6.6): every
// entitlement.changes record reconciles the user's scheduled_push row against the entitlement
// in the database (trial, auto-renew on => due trial_ends_at - 2 days; anything else cancels),
// and one leader drains due rows into push.requests every minute, deferring past quiet hours.
// Reminders bypass the event daily cap.
package trial

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/notifier/internal/bus"
	"github.com/squelch/squelch/services/notifier/internal/fanout"
	"github.com/squelch/squelch/services/notifier/internal/metrics"
	"github.com/squelch/squelch/services/notifier/internal/policy"
	"github.com/squelch/squelch/services/notifier/internal/store"
)

// Store is the database the trial reminder stage needs.
type Store interface {
	CurrentEntitlement(ctx context.Context, userID string) (store.Entitlement, bool, error)
	ScheduleTrialReminder(ctx context.Context, userID string, e store.Entitlement, due time.Time) (bool, error)
	CancelTrialReminders(ctx context.Context, userID, reason string) (int64, error)
	DueScheduled(ctx context.Context, limit int) ([]store.Scheduled, error)
	Targets(ctx context.Context, market map[string]string) (map[string]*store.Target, error)
	DeferScheduled(ctx context.Context, id string, until time.Time) error
	MarkEnqueued(ctx context.Context, ids []string) error
	CancelScheduled(ctx context.Context, id, reason string) error
}

// Producer writes push.requests.
type Producer interface {
	Produce(ctx context.Context, recs ...*kgo.Record) error
}

// Reminders is the entitlement.changes handler and the scheduled_push drainer.
type Reminders struct {
	Store     Store
	Producer  Producer
	PushTopic string
	AppName   string
	Scheme    string
	Log       *slog.Logger
	Now       func() time.Time
}

func (t *Reminders) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

// Handle processes one entitlement.changes record.
func (t *Reminders) Handle(ctx context.Context, r *kgo.Record) error {
	var in contracts.TopicEntitlementChange
	if err := json.Unmarshal(r.Value, &in); err != nil {
		return bus.Permanent(fmt.Errorf("entitlement.changes: %w", err))
	}
	if in.UserID == "" {
		return bus.Permanent(errors.New("entitlement.changes: user_id missing"))
	}
	err := t.Reconcile(ctx, in.UserID)
	if err != nil && store.IsPermanent(err) {
		return bus.Permanent(err)
	}
	return err
}

// wanted reports whether the entitlement should have a pending reminder, or why not.
func wanted(e store.Entitlement, now time.Time) (bool, string) {
	switch {
	case e.Status != "trial":
		return false, "status_" + e.Status
	case !e.WillRenew:
		return false, "will_renew_false" // the user cancelled: cancel the reminder too (§6.6)
	case e.Product == "flight_pass":
		return false, "no_trial_product"
	case e.TrialEndsAt == nil:
		return false, "no_trial_end"
	case !policy.ReminderWorthSending(*e.TrialEndsAt, now):
		return false, "trial_ending"
	}
	return true, ""
}

// Reconcile makes the user's scheduled reminder match their current entitlement.
func (t *Reminders) Reconcile(ctx context.Context, userID string) error {
	log := t.Log.With("user_hash", fanout.UserHash(userID))
	e, ok, err := t.Store.CurrentEntitlement(ctx, userID)
	if err != nil {
		return err
	}
	reason := "no_entitlement"
	if ok {
		var want bool
		if want, reason = wanted(e, t.now()); want {
			changed, err := t.Store.ScheduleTrialReminder(ctx, userID, e, policy.ReminderDue(*e.TrialEndsAt))
			if err != nil {
				return err
			}
			if changed {
				metrics.TrialReminders.WithLabelValues("scheduled").Inc()
				log.Info("trial reminder scheduled", "due_at", policy.ReminderDue(*e.TrialEndsAt))
			}
			return nil
		}
	}
	n, err := t.Store.CancelTrialReminders(ctx, userID, reason)
	if err != nil {
		return err
	}
	if n > 0 {
		metrics.TrialReminders.WithLabelValues("cancelled").Add(float64(n))
		log.Info("trial reminder cancelled", "reason", reason)
	}
	return nil
}

// Drain produces every due reminder (call only on the leader).
func (t *Reminders) Drain(ctx context.Context) error {
	due, err := t.Store.DueScheduled(ctx, 500)
	if err != nil {
		return err
	}
	now := t.now()
	var recs []*kgo.Record
	var ids []string
	for _, s := range due {
		if s.Deleted {
			_ = t.cancel(ctx, s, "user_deleted")
			continue
		}
		if s.Kind != "trial_reminder" {
			_ = t.cancel(ctx, s, "unknown_kind")
			continue
		}
		// Re-check at send time: the user may have cancelled since it was scheduled.
		e, ok, err := t.Store.CurrentEntitlement(ctx, s.UserID)
		if err != nil {
			return err
		}
		if !ok || e.ID != s.Ref {
			_ = t.cancel(ctx, s, "superseded")
			continue
		}
		if want, reason := wanted(e, now); !want {
			_ = t.cancel(ctx, s, reason)
			continue
		}
		targets, err := t.Store.Targets(ctx, map[string]string{s.UserID: s.Market})
		if err != nil {
			return err
		}
		tg := targets[s.UserID]
		if tg == nil || len(tg.Devices) == 0 {
			// The app also schedules a local notification at purchase; nothing to push to.
			metrics.PushSuppressed.WithLabelValues("no_token").Inc()
			_ = t.cancel(ctx, s, "no_token")
			continue
		}
		if len(policy.Deliverable(tg.Devices, now)) == 0 {
			until := policy.QuietUntil(tg.Devices, now)
			if err := t.Store.DeferScheduled(ctx, s.ID, until); err != nil {
				return err
			}
			metrics.PushSuppressed.WithLabelValues("quiet_hours").Inc()
			metrics.TrialReminders.WithLabelValues("deferred").Inc()
			continue
		}
		b, err := json.Marshal(contracts.TopicPushRequest{
			SchemaVersion: 1, EventID: s.ID, UserID: s.UserID,
			Title:    policy.TrialTitle(t.AppName),
			Body:     policy.TrialBody(e.Product, *e.TrialEndsAt, tg.Zone),
			DeepLink: policy.SubscriptionLink(t.Scheme),
			Kind:     ptr("trial_reminder"),
		})
		if err != nil {
			return err
		}
		recs = append(recs, &kgo.Record{Topic: t.PushTopic, Key: []byte(s.UserID), Value: b})
		ids = append(ids, s.ID)
	}
	if err := t.Producer.Produce(ctx, recs...); err != nil {
		return err
	}
	if err := t.Store.MarkEnqueued(ctx, ids); err != nil {
		return err
	}
	if len(ids) > 0 {
		metrics.TrialReminders.WithLabelValues("enqueued").Add(float64(len(ids)))
		t.Log.Info("trial reminders enqueued", "count", len(ids))
	}
	return nil
}

func (t *Reminders) cancel(ctx context.Context, s store.Scheduled, reason string) error {
	err := t.Store.CancelScheduled(ctx, s.ID, reason)
	if err == nil {
		metrics.TrialReminders.WithLabelValues("cancelled").Inc()
	} else {
		t.Log.Warn("cancelling scheduled push failed", "err", err)
	}
	return err
}

func ptr[T any](v T) *T { return &v }

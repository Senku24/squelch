// Package sender consumes push.requests and delivers them: ledger first (push_ledger for event
// pushes, scheduled_push.sent_at for trial reminders), then one send per device outside quiet
// hours. A replayed request finds the ledger row and sends nothing (docs/BACKEND.md §6).
package sender

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/notifier/internal/bus"
	"github.com/squelch/squelch/services/notifier/internal/fanout"
	"github.com/squelch/squelch/services/notifier/internal/metrics"
	"github.com/squelch/squelch/services/notifier/internal/policy"
	"github.com/squelch/squelch/services/notifier/internal/push"
	"github.com/squelch/squelch/services/notifier/internal/store"
)

// Store is the database the sender needs.
type Store interface {
	UserMarket(ctx context.Context, userID string) (string, bool, error)
	Targets(ctx context.Context, market map[string]string) (map[string]*store.Target, error)
	LedgerInsert(ctx context.Context, eventID, userID string) (bool, error)
	ClaimScheduled(ctx context.Context, id, userID string) (bool, error)
	DeleteToken(ctx context.Context, userID, token string) error
}

// Sender is the push.requests handler.
type Sender struct {
	Store      Store
	Providers  map[string]push.Provider // ios, android
	MaxPushAge time.Duration
	Limiter    *Limiter
	Log        *slog.Logger
	Now        func() time.Time
}

func (s *Sender) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func dbErr(err error) error {
	if store.IsPermanent(err) {
		return bus.Permanent(err)
	}
	return err
}

// Handle processes one push.requests record.
func (s *Sender) Handle(ctx context.Context, r *kgo.Record) error {
	var req contracts.TopicPushRequest
	if err := json.Unmarshal(r.Value, &req); err != nil {
		return bus.Permanent(fmt.Errorf("push.requests: %w", err))
	}
	if req.EventID == "" || req.UserID == "" || req.Title == "" {
		return bus.Permanent(errors.New("push.requests: event_id, user_id and title are required"))
	}
	kind := "event"
	if req.Kind != nil && *req.Kind != "" {
		kind = *req.Kind
	}
	if kind != "event" && kind != "trial_reminder" {
		return bus.Permanent(fmt.Errorf("push.requests: unknown kind %q", kind))
	}
	log := s.Log.With("user_hash", fanout.UserHash(req.UserID), "kind", kind, "id", req.EventID)
	now := s.now()
	if kind == "event" && !r.Timestamp.IsZero() && now.Sub(r.Timestamp) > s.MaxPushAge {
		metrics.PushSent.WithLabelValues("stale").Inc()
		return nil
	}

	market, ok, err := s.Store.UserMarket(ctx, req.UserID)
	if err != nil {
		return dbErr(err)
	}
	if !ok {
		metrics.PushSent.WithLabelValues("cancelled").Inc() // deleted account
		return nil
	}
	targets, err := s.Store.Targets(ctx, map[string]string{req.UserID: market})
	if err != nil {
		return dbErr(err)
	}
	t := targets[req.UserID]
	if t == nil || len(t.Devices) == 0 {
		metrics.PushSuppressed.WithLabelValues("no_token").Inc()
		return nil
	}
	devs := policy.Deliverable(t.Devices, now)
	if len(devs) == 0 {
		// Event pushes are not worth delivering hours late; trial reminders stay unsent and the
		// scheduler re-produces and defers them past quiet hours.
		metrics.PushSuppressed.WithLabelValues("quiet_hours").Inc()
		return nil
	}

	// Ledger first, then send: a crash between the two loses a push, never duplicates one.
	var first bool
	if kind == "event" {
		first, err = s.Store.LedgerInsert(ctx, req.EventID, req.UserID)
	} else {
		first, err = s.Store.ClaimScheduled(ctx, req.EventID, req.UserID)
	}
	if err != nil {
		return dbErr(err)
	}
	if !first {
		metrics.PushSent.WithLabelValues("duplicate").Inc()
		metrics.PushSuppressed.WithLabelValues("dedupe").Inc()
		return nil
	}

	msg := push.Message{ID: req.EventID, Kind: kind, Title: req.Title, Body: req.Body, DeepLink: req.DeepLink, TTL: time.Hour}
	if req.Severity != nil {
		msg.Severity = *req.Severity
	}
	if kind == "trial_reminder" {
		msg.TTL = 24 * time.Hour
	}
	// Sends are no longer retried by Kafka once the ledger row exists: use a context that
	// survives shutdown long enough to finish this user's devices.
	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, d := range devs {
		p := s.Providers[d.Platform]
		if p == nil {
			metrics.PushSent.WithLabelValues("error").Inc()
			log.Warn("no provider for platform", "platform", d.Platform)
			continue
		}
		wg.Go(func() { s.sendOne(sendCtx, log, p, req.UserID, d, msg) })
	}
	wg.Wait()
	return nil
}

func (s *Sender) sendOne(ctx context.Context, log *slog.Logger, p push.Provider, userID string, d policy.Device, m push.Message) {
	if s.Limiter != nil {
		if err := s.Limiter.Wait(ctx); err != nil {
			metrics.PushSent.WithLabelValues("error").Inc()
			return
		}
	}
	start := time.Now()
	out, err := p.Send(ctx, d.Token, m)
	metrics.SendSeconds.WithLabelValues(d.Platform).Observe(time.Since(start).Seconds())
	metrics.PushSent.WithLabelValues(string(out)).Inc()
	switch out {
	case push.Sent, push.DryRun:
		log.Debug("push sent", "platform", d.Platform, "result", out)
	case push.InvalidToken:
		if derr := s.Store.DeleteToken(context.WithoutCancel(ctx), userID, d.Token); derr != nil {
			log.Warn("deleting invalid token failed", "platform", d.Platform, "err", derr)
		} else {
			metrics.TokensDeleted.WithLabelValues(d.Platform).Inc()
			log.Info("invalid push token deleted", "platform", d.Platform, "reason", err)
		}
	default:
		log.Warn("push failed", "platform", d.Platform, "result", out, "err", err)
	}
}

// Limiter is a token bucket shared by every send of the process (a per-event storm guard on
// top of the daily cap: APNs and FCM throttle bursts).
type Limiter struct {
	mu     sync.Mutex
	rate   float64
	burst  float64
	tokens float64
	last   time.Time
}

// NewLimiter allows rate sends per second with a one-second burst.
func NewLimiter(rate float64) *Limiter {
	return &Limiter{rate: rate, burst: max(1, rate), tokens: max(1, rate), last: time.Now()}
}

// Wait blocks until a token is available or ctx ends.
func (l *Limiter) Wait(ctx context.Context) error {
	for {
		l.mu.Lock()
		now := time.Now()
		l.tokens = min(l.burst, l.tokens+now.Sub(l.last).Seconds()*l.rate)
		l.last = now
		if l.tokens >= 1 {
			l.tokens--
			l.mu.Unlock()
			return nil
		}
		wait := time.Duration((1 - l.tokens) / l.rate * float64(time.Second))
		l.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

package trial

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/notifier/internal/bus"
	"github.com/squelch/squelch/services/notifier/internal/fake"
	"github.com/squelch/squelch/services/notifier/internal/policy"
	"github.com/squelch/squelch/services/notifier/internal/store"
)

const u = "0193b0f4-2222-7a10-9a2b-3c4d5e6f7a8b"

func change() *kgo.Record {
	return &kgo.Record{Value: []byte(`{"schema_version":1,"user_id":"` + u + `","product":"annual","status":"trial","expires_at":null,"trial_ends_at":"2026-12-16T16:34:12.000Z","will_renew":true}`)}
}

func setup(now time.Time) (*fake.Store, *fake.Producer, *Reminders) {
	st := fake.New()
	ends := time.Date(2026, 12, 16, 16, 34, 12, 0, time.UTC)
	st.Ents[u] = store.Entitlement{ID: "ent-1", Product: "annual", Status: "trial", TrialEndsAt: &ends, WillRenew: true}
	st.Users[u] = &fake.User{Market: "US", Devices: []policy.Device{{Token: "t", Platform: "ios"}}}
	fake.NowFn = func() time.Time { return now }
	p := &fake.Producer{}
	return st, p, &Reminders{Store: st, Producer: p, PushTopic: "push.requests", AppName: "Squelch", Scheme: "squelch",
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return now }}
}

func only(st *fake.Store) *fake.Row {
	for _, r := range st.Scheduled {
		return r
	}
	return nil
}

func TestScheduleAndCancel(t *testing.T) {
	now := time.Date(2026, 12, 9, 16, 34, 12, 0, time.UTC) // purchase day
	st, _, r := setup(now)
	ctx := context.Background()
	for range 2 { // replayed change: one row
		if err := r.Handle(ctx, change()); err != nil {
			t.Fatal(err)
		}
	}
	if len(st.Scheduled) != 1 {
		t.Fatalf("rows %d", len(st.Scheduled))
	}
	row := only(st)
	if !row.DueAt.Equal(time.Date(2026, 12, 14, 16, 34, 12, 0, time.UTC)) || row.Cancelled {
		t.Fatalf("due %v", row.DueAt)
	}
	// The user cancels auto-renew: the reminder is cancelled (§6.6), whatever the payload says.
	e := st.Ents[u]
	e.WillRenew = false
	st.Ents[u] = e
	_ = r.Handle(ctx, change())
	if !row.Cancelled || row.Reason != "will_renew_false" {
		t.Fatalf("not cancelled: %+v", row)
	}
	// Re-enabling auto-renew re-arms it.
	e.WillRenew = true
	st.Ents[u] = e
	_ = r.Handle(ctx, change())
	if row.Cancelled {
		t.Fatal("not re-armed")
	}
	// Converting to a paid subscription cancels it.
	e.Status = "active"
	st.Ents[u] = e
	_ = r.Handle(ctx, change())
	if !row.Cancelled || row.Reason != "status_active" {
		t.Fatalf("%+v", row)
	}
	if err := r.Handle(ctx, &kgo.Record{Value: []byte(`{}`)}); !bus.IsPermanent(err) {
		t.Errorf("missing user: %v", err)
	}
}

func TestDrain(t *testing.T) {
	sched := time.Date(2026, 12, 9, 16, 34, 12, 0, time.UTC)
	st, p, r := setup(sched)
	ctx := context.Background()
	_ = r.Handle(ctx, change())
	// Not due yet.
	if err := r.Drain(ctx); err != nil || len(p.Take()) != 0 {
		t.Fatal("drained early")
	}
	due := time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC) // 12:00 New York
	fake.NowFn = func() time.Time { return due }
	r.Now = func() time.Time { return due }
	if err := r.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	recs := p.Take()
	if len(recs) != 1 {
		t.Fatalf("enqueued %d", len(recs))
	}
	var req contracts.TopicPushRequest
	_ = json.Unmarshal(recs[0].Value, &req)
	if *req.Kind != "trial_reminder" || req.EventID != only(st).ID || req.UserID != u || req.DeepLink != "squelch://settings/subscription" ||
		req.Title != "Your Squelch trial ends in 2 days" || !strings.Contains(req.Body, "16 Dec") {
		t.Errorf("%+v", req)
	}
	if err := r.Drain(ctx); err != nil || len(p.Take()) != 0 {
		t.Fatal("enqueued twice")
	}
}

func TestDrainDefersQuietAndCancelsStale(t *testing.T) {
	due := time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC)
	st, p, r := setup(due.Add(-5 * 24 * time.Hour))
	ctx := context.Background()
	_ = r.Handle(ctx, change())
	fake.NowFn = func() time.Time { return due }
	r.Now = func() time.Time { return due }
	ny, _ := time.LoadLocation("America/New_York")
	st.Users[u].Devices[0].Quiet = &policy.Quiet{Start: 11 * time.Hour, End: 13 * time.Hour, Loc: ny}
	_ = r.Drain(ctx)
	if len(p.Take()) != 0 || !only(st).DueAt.Equal(time.Date(2026, 12, 14, 13, 0, 0, 0, ny)) {
		t.Fatalf("not deferred: %v", only(st).DueAt)
	}
	// Entitlement replaced by a new one before sending: cancelled as superseded.
	st.Users[u].Devices[0].Quiet = nil
	only(st).DueAt = due
	e := st.Ents[u]
	e.ID = "ent-2"
	st.Ents[u] = e
	_ = r.Drain(ctx)
	if len(p.Take()) != 0 || !only(st).Cancelled || only(st).Reason != "superseded" {
		t.Fatalf("%+v", only(st))
	}
}

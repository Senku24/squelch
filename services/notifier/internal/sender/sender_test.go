package sender

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/notifier/internal/bus"
	"github.com/squelch/squelch/services/notifier/internal/fake"
	"github.com/squelch/squelch/services/notifier/internal/fanout"
	"github.com/squelch/squelch/services/notifier/internal/policy"
	"github.com/squelch/squelch/services/notifier/internal/push"
	"github.com/squelch/squelch/services/notifier/internal/store"
)

type recorder struct {
	mu    sync.Mutex
	sends map[string]int // token -> count
	bad   map[string]bool
}

func (r *recorder) Send(_ context.Context, token string, _ push.Message) (push.Outcome, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.bad[token] {
		return push.InvalidToken, nil
	}
	r.sends[token]++
	return push.Sent, nil
}

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

const evID = "0193b0f3-1111-7a10-9a2b-3c4d5e6f7a8b"

// The WP10 acceptance in miniature: mayday_bird_strike produces one push per subscribed user,
// and replaying the event (and duplicated push.requests) produces no duplicate pushes.
func TestBirdStrikeEndToEndNoDuplicates(t *testing.T) {
	now := time.Now()
	st := fake.New()
	live := "live"
	pub := now.Add(-time.Minute)
	st.Events[evID] = store.EventState{Status: "published", PublishedAt: &pub, FeedLegal: &live}
	airport := policy.Sub{ScopeKind: "airport", ScopeValue: "KSFO", MinSeverity: "high"}
	users := []string{"00000000-0000-7000-8000-00000000000a", "00000000-0000-7000-8000-00000000000b", "00000000-0000-7000-8000-00000000000c"}
	st.Users[users[0]] = &fake.User{Market: "US", Subs: []policy.Sub{airport}, Devices: []policy.Device{{Token: "ios-a", Platform: "ios"}}}
	st.Users[users[1]] = &fake.User{Market: "CA", Premium: true, Subs: []policy.Sub{airport}, Devices: []policy.Device{{Token: "ios-b", Platform: "ios"}, {Token: "and-b", Platform: "android"}}}
	st.Users[users[2]] = &fake.User{Market: "IN", Premium: true, Subs: []policy.Sub{{ScopeKind: "aircraft", ScopeValue: "a4c2f1", MinSeverity: "low"}}, Devices: []policy.Device{{Token: "dead-c", Platform: "android"}, {Token: "and-c", Platform: "android"}}}
	prod := &fake.Producer{}
	f := &fanout.Fanout{Store: st, Producer: prod, PushTopic: "push.requests", Scheme: "squelch", MaxEventAge: 30 * time.Minute, DefaultCap: 5, Log: discard}
	rec := &recorder{sends: map[string]int{}, bad: map[string]bool{"dead-c": true}}
	s := &Sender{Store: st, Providers: map[string]push.Provider{"ios": rec, "android": rec}, MaxPushAge: time.Hour, Limiter: NewLimiter(1000), Log: discard}

	ev, _ := json.Marshal(map[string]any{"id": evID, "type": "bird_strike", "severity": "high", "status": "published",
		"title": "Bird strike on departure", "summary": "UAL 2209 is returning to 28L", "airport_icao": "KSFO",
		"feed_id": "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b", "icao24": "a4c2f1", "published_at": pub})
	ctx := context.Background()
	var all []*kgo.Record
	for range 3 { // the event replayed three times
		if err := f.Handle(ctx, &kgo.Record{Value: ev}); err != nil {
			t.Fatal(err)
		}
		all = append(all, prod.Take()...)
	}
	if len(all) != 3 {
		t.Fatalf("push.requests: %d, want one per subscriber (3)", len(all))
	}
	all = append(all, all...) // and every push.request delivered twice
	for _, r := range all {
		if err := s.Handle(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	for tok, want := range map[string]int{"ios-a": 1, "ios-b": 1, "and-b": 1, "and-c": 1} {
		if rec.sends[tok] != want {
			t.Errorf("%s sent %d times, want %d", tok, rec.sends[tok], want)
		}
	}
	if len(st.Deleted) != 1 || st.Deleted[0] != "dead-c" || len(st.Users[users[2]].Devices) != 1 {
		t.Errorf("invalid token not deleted: %v", st.Deleted)
	}
	if len(st.Ledger) != 3 {
		t.Errorf("ledger rows %d, want 3", len(st.Ledger))
	}
}

func req(t *testing.T, kind, id, user string) *kgo.Record {
	b, _ := json.Marshal(contracts.TopicPushRequest{SchemaVersion: 1, EventID: id, UserID: user, Title: "T", Body: "B", DeepLink: "squelch://x", Kind: &kind})
	return &kgo.Record{Value: b, Timestamp: time.Now()}
}

func TestSenderRules(t *testing.T) {
	ctx := context.Background()
	const u = "00000000-0000-7000-8000-000000000001"
	st := fake.New()
	la, _ := time.LoadLocation("America/Los_Angeles")
	h := time.Now().In(la).Hour()
	allDay := &policy.Quiet{Start: time.Duration(h) * time.Hour, End: time.Duration((h+2)%24) * time.Hour, Loc: la}
	st.Users[u] = &fake.User{Market: "US", Devices: []policy.Device{{Token: "q", Platform: "ios", Quiet: allDay}, {Token: "ok", Platform: "ios"}}}
	rec := &recorder{sends: map[string]int{}}
	s := &Sender{Store: st, Providers: map[string]push.Provider{"ios": rec}, MaxPushAge: time.Hour, Log: discard}

	if err := s.Handle(ctx, req(t, "event", evID, u)); err != nil {
		t.Fatal(err)
	}
	if rec.sends["q"] != 0 || rec.sends["ok"] != 1 {
		t.Errorf("quiet device must be skipped: %v", rec.sends)
	}
	// Stale event request: dropped.
	old := req(t, "event", "0193b0f3-2222-7a10-9a2b-3c4d5e6f7a8b", u)
	old.Timestamp = time.Now().Add(-2 * time.Hour)
	_ = s.Handle(ctx, old)
	if rec.sends["ok"] != 1 {
		t.Error("stale request sent")
	}
	// Trial reminder: claimed once through scheduled_push.
	st.Scheduled["sp-1"] = &fake.Row{Scheduled: store.Scheduled{ID: "sp-1", UserID: u, Kind: "trial_reminder"}}
	_ = s.Handle(ctx, req(t, "trial_reminder", "sp-1", u))
	_ = s.Handle(ctx, req(t, "trial_reminder", "sp-1", u))
	if rec.sends["ok"] != 2 || !st.Scheduled["sp-1"].Sent {
		t.Errorf("trial reminder: %v", rec.sends)
	}
	// Cancelled reminder: not sent.
	st.Scheduled["sp-2"] = &fake.Row{Scheduled: store.Scheduled{ID: "sp-2", UserID: u, Kind: "trial_reminder"}, Cancelled: true}
	_ = s.Handle(ctx, req(t, "trial_reminder", "sp-2", u))
	if rec.sends["ok"] != 2 {
		t.Error("cancelled reminder sent")
	}
	// Deleted user, unknown kind, bad JSON.
	st.Users[u].Deleted = true
	_ = s.Handle(ctx, req(t, "event", "0193b0f3-3333-7a10-9a2b-3c4d5e6f7a8b", u))
	if rec.sends["ok"] != 2 {
		t.Error("deleted user pushed")
	}
	if err := s.Handle(ctx, req(t, "sms", evID, u)); !bus.IsPermanent(err) {
		t.Errorf("unknown kind: %v", err)
	}
	if err := s.Handle(ctx, &kgo.Record{Value: []byte("x")}); !bus.IsPermanent(err) {
		t.Errorf("bad json: %v", err)
	}
}

func TestLimiter(t *testing.T) {
	l := NewLimiter(100)
	start := time.Now()
	for range 120 {
		if err := l.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d < 150*time.Millisecond {
		t.Errorf("120 sends at 100/s with burst 100 took %v", d)
	}
}

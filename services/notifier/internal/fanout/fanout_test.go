package fanout

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/notifier/internal/bus"
	"github.com/squelch/squelch/services/notifier/internal/fake"
	"github.com/squelch/squelch/services/notifier/internal/policy"
	"github.com/squelch/squelch/services/notifier/internal/store"
)

const (
	evID = "0193b0f3-1111-7a10-9a2b-3c4d5e6f7a8b"
	u1   = "00000000-0000-7000-8000-000000000001"
	u2   = "00000000-0000-7000-8000-000000000002"
	u3   = "00000000-0000-7000-8000-000000000003"
	u4   = "00000000-0000-7000-8000-000000000004"
	u5   = "00000000-0000-7000-8000-000000000005"
)

var now = time.Date(2026, 12, 9, 16, 36, 0, 0, time.UTC)

func eventRecord(t *testing.T, id, typ, sev, status string, published time.Time) *kgo.Record {
	t.Helper()
	b, err := json.Marshal(map[string]any{"id": id, "type": typ, "severity": sev, "status": status,
		"title": "Bird strike on departure", "summary": "UAL 2209 reported a bird strike climbing out of 28L and is returning.",
		"airport_icao": "KSFO", "feed_id": "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b", "icao24": "a4c2f1",
		"detected_at": published.Add(-time.Minute), "published_at": published})
	if err != nil {
		t.Fatal(err)
	}
	return &kgo.Record{Topic: "events.confirmed", Key: []byte(id), Value: b,
		Headers: []kgo.RecordHeader{{Key: "trace_id", Value: []byte("tr-1")}}}
}

func dev(tok string) policy.Device { return policy.Device{Token: tok, Platform: "ios"} }

func setup() (*fake.Store, *fake.Producer, *Fanout) {
	st := fake.New()
	live := "live"
	pub := now.Add(-time.Minute)
	st.Events[evID] = store.EventState{Status: "published", PublishedAt: &pub, FeedLegal: &live}
	airport := policy.Sub{ScopeKind: "airport", ScopeValue: "KSFO", MinSeverity: "high"}
	st.Users[u1] = &fake.User{Market: "US", Subs: []policy.Sub{airport}, Devices: []policy.Device{dev("t1")}}                     // free, airport high
	st.Users[u2] = &fake.User{Market: "UK", Premium: true, Subs: []policy.Sub{{ScopeKind: "event_type", ScopeValue: "bird_strike", MinSeverity: "low"}}, Devices: []policy.Device{dev("t2a"), {Token: "t2b", Platform: "android"}}}
	st.Users[u3] = &fake.User{Market: "US", Premium: true, Subs: []policy.Sub{{ScopeKind: "airport", ScopeValue: "KJFK", MinSeverity: "low"}}, Devices: []policy.Device{dev("t3")}}
	st.Users[u4] = &fake.User{Market: "US", Subs: []policy.Sub{airport}} // no devices
	la, _ := time.LoadLocation("America/Los_Angeles")
	quiet := &policy.Quiet{Start: 8 * time.Hour, End: 9 * time.Hour, Loc: la} // 16:36Z = 08:36 PST
	st.Users[u5] = &fake.User{Market: "US", Premium: true, Subs: []policy.Sub{airport}, Devices: []policy.Device{{Token: "t5", Platform: "ios", Quiet: quiet}}}
	p := &fake.Producer{}
	f := &Fanout{Store: st, Producer: p, PushTopic: "push.requests", Scheme: "squelch", MaxEventAge: 30 * time.Minute,
		DefaultCap: 5, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return now }}
	return st, p, f
}

func TestBirdStrikeOnePushPerSubscriber(t *testing.T) {
	st, p, f := setup()
	ctx := context.Background()
	rec := eventRecord(t, evID, "bird_strike", "high", "published", now.Add(-time.Minute))
	if err := f.Handle(ctx, rec); err != nil {
		t.Fatal(err)
	}
	got := map[string]contracts.TopicPushRequest{}
	for _, r := range p.Take() {
		var req contracts.TopicPushRequest
		if err := json.Unmarshal(r.Value, &req); err != nil {
			t.Fatal(err)
		}
		if string(r.Key) != req.UserID || len(r.Headers) != 1 || string(r.Headers[0].Value) != "tr-1" {
			t.Errorf("key/trace header: %q %v", r.Key, r.Headers)
		}
		got[req.UserID] = req
	}
	if len(got) != 2 || got[u1].EventID != evID || got[u2].EventID != evID {
		t.Fatalf("want pushes for u1 and u2 only, got %v", got)
	}
	r := got[u1]
	if r.Title != "Bird strike on departure" || r.DeepLink != "squelch://event/"+evID || *r.Kind != "event" || *r.Severity != "high" ||
		r.Body != "UAL 2209 reported a bird strike climbing out of 28L and is returning. Tap to listen." {
		t.Errorf("payload %+v", r)
	}
	if st.Fanout[[2]string{evID, u5}] != store.DecisionQuiet {
		t.Errorf("u5 in quiet hours: %q", st.Fanout[[2]string{evID, u5}])
	}
	// Replay: no new requests, no extra cap consumption.
	if err := f.Handle(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if n := len(p.Take()); n != 0 {
		t.Fatalf("replay produced %d requests", n)
	}
	if st.Daily[u1+"|2026-12-09"] != 1 {
		t.Errorf("cap counted %d times", st.Daily[u1+"|2026-12-09"])
	}
}

func TestRequeueAfterProduceFailure(t *testing.T) {
	_, p, f := setup()
	ctx := context.Background()
	rec := eventRecord(t, evID, "bird_strike", "high", "published", now.Add(-time.Minute))
	p.Err = errors.New("broker down")
	if err := f.Handle(ctx, rec); err == nil || bus.IsPermanent(err) {
		t.Fatalf("want transient error, got %v", err)
	}
	p.Err = nil
	if err := f.Handle(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if n := len(p.Take()); n != 2 {
		t.Fatalf("retry produced %d, want 2 (pending decisions re-produced)", n)
	}
}

func TestDailyCap(t *testing.T) {
	st, p, f := setup()
	one := 1
	st.Flag = &one
	second := "0193b0f3-2222-7a10-9a2b-3c4d5e6f7a8b"
	pub := now.Add(-time.Minute)
	live := "live"
	st.Events[second] = store.EventState{Status: "published", PublishedAt: &pub, FeedLegal: &live}
	ctx := context.Background()
	_ = f.Handle(ctx, eventRecord(t, evID, "bird_strike", "high", "published", pub))
	_ = f.Handle(ctx, eventRecord(t, second, "bird_strike", "high", "published", pub))
	if n := len(p.Take()); n != 2 {
		t.Fatalf("cap 1 across two events: %d requests, want 2", n)
	}
	if st.Fanout[[2]string{second, u1}] != store.DecisionCap {
		t.Errorf("second event for u1: %q", st.Fanout[[2]string{second, u1}])
	}
	// A user's own cap overrides the flag.
	three := 3
	st.Users[u1].Pref.DailyCap = &three
	third := "0193b0f3-3333-7a10-9a2b-3c4d5e6f7a8b"
	st.Events[third] = store.EventState{Status: "published", PublishedAt: &pub, FeedLegal: &live}
	_ = f.Handle(ctx, eventRecord(t, third, "bird_strike", "high", "published", pub))
	if st.Fanout[[2]string{third, u1}] != "queued" {
		t.Errorf("pref cap: %q", st.Fanout[[2]string{third, u1}])
	}
}

func TestNotPushed(t *testing.T) {
	ctx := context.Background()
	pending, killed := "pending_legal", "disabled"
	cases := map[string]func(*fake.Store) *kgo.Record{
		"not published": func(*fake.Store) *kgo.Record { return eventRecord(t, evID, "bird_strike", "high", "confirmed", now) },
		"stale":         func(*fake.Store) *kgo.Record { return eventRecord(t, evID, "bird_strike", "high", "published", now.Add(-2*time.Hour)) },
		"unknown":       func(*fake.Store) *kgo.Record { return eventRecord(t, "0193b0f3-9999-7a10-9a2b-3c4d5e6f7a8b", "bird_strike", "high", "published", now) },
		"hijack":        func(*fake.Store) *kgo.Record { return eventRecord(t, evID, "hijack", "high", "published", now) },
		"blocked aircraft": func(s *fake.Store) *kgo.Record {
			e := s.Events[evID]
			e.Blocked = true
			s.Events[evID] = e
			return eventRecord(t, evID, "bird_strike", "high", "published", now)
		},
		"pending_legal feed": func(s *fake.Store) *kgo.Record {
			e := s.Events[evID]
			e.FeedLegal = &pending
			s.Events[evID] = e
			return eventRecord(t, evID, "bird_strike", "high", "published", now)
		},
		"killed feed": func(s *fake.Store) *kgo.Record {
			e := s.Events[evID]
			e.FeedLegal = &killed
			s.Events[evID] = e
			return eventRecord(t, evID, "bird_strike", "high", "published", now)
		},
		"db not published": func(s *fake.Store) *kgo.Record {
			e := s.Events[evID]
			e.Status = "confirmed"
			s.Events[evID] = e
			return eventRecord(t, evID, "bird_strike", "high", "published", now)
		},
	}
	for name, mk := range cases {
		st, p, f := setup()
		if err := f.Handle(ctx, mk(st)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if n := len(p.Take()); n != 0 {
			t.Errorf("%s: %d pushes", name, n)
		}
	}
	_, _, f := setup()
	if err := f.Handle(ctx, &kgo.Record{Value: []byte("{nope")}); !bus.IsPermanent(err) {
		t.Errorf("bad json: %v", err)
	}
	if err := f.Handle(ctx, &kgo.Record{Value: []byte(`{"type":"bird_strike"}`)}); !bus.IsPermanent(err) {
		t.Errorf("missing id: %v", err)
	}
}

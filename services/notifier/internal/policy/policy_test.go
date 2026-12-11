package policy

import (
	"strings"
	"testing"
	"time"
)

var birdStrike = Event{ID: "e1", Type: "bird_strike", Severity: "high", Title: "Bird strike on departure",
	Summary: "UAL 2209 reported a bird strike climbing out of 28L and is returning", AirportICAO: "KSFO",
	FeedID: "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b", Icao24: "a4c2f1"}

func TestEligible(t *testing.T) {
	airport := Sub{ScopeKind: "airport", ScopeValue: "KSFO", MinSeverity: "high"}
	cases := []struct {
		name    string
		ev      Event
		subs    []Sub
		premium bool
		ok      bool
		reason  string
	}{
		{"free airport high", birdStrike, []Sub{airport}, false, true, ""},
		{"airport case-insensitive", birdStrike, []Sub{{ScopeKind: "airport", ScopeValue: "ksfo", MinSeverity: "high"}}, true, true, ""},
		{"other airport", birdStrike, []Sub{{ScopeKind: "airport", ScopeValue: "KJFK", MinSeverity: "low"}}, true, false, ReasonNoMatch},
		{"feed", birdStrike, []Sub{{ScopeKind: "feed", ScopeValue: birdStrike.FeedID, MinSeverity: "medium"}}, true, true, ""},
		{"aircraft", birdStrike, []Sub{{ScopeKind: "aircraft", ScopeValue: "a4c2f1", MinSeverity: "low"}}, true, true, ""},
		{"event type", birdStrike, []Sub{{ScopeKind: "event_type", ScopeValue: "bird_strike", MinSeverity: "low"}}, true, true, ""},
		{"free feed scope", birdStrike, []Sub{{ScopeKind: "feed", ScopeValue: birdStrike.FeedID, MinSeverity: "low"}}, false, false, ReasonTier},
		{"free medium", Event{Type: "go_around", Severity: "medium", AirportICAO: "KSFO"}, []Sub{{ScopeKind: "airport", ScopeValue: "KSFO", MinSeverity: "low"}}, false, false, ReasonTier},
		{"below min severity", Event{Type: "go_around", Severity: "medium", AirportICAO: "KSFO"}, []Sub{airport}, true, false, ReasonSeverity},
		{"medium allowed", Event{Type: "go_around", Severity: "medium", AirportICAO: "KSFO"}, []Sub{{ScopeKind: "airport", ScopeValue: "KSFO", MinSeverity: "medium"}}, true, true, ""},
		{"hijack never", Event{Type: "hijack", Severity: "high", AirportICAO: "KSFO"}, []Sub{airport}, true, false, ReasonHijack},
		{"banter opted out", Event{Type: "banter", Severity: "low", AirportICAO: "KSFO"}, []Sub{{ScopeKind: "airport", ScopeValue: "KSFO", MinSeverity: "low"}}, true, false, ReasonBanter},
		{"banter opted in", Event{Type: "banter", Severity: "low", AirportICAO: "KSFO"}, []Sub{{ScopeKind: "airport", ScopeValue: "KSFO", MinSeverity: "high", IncludeBanter: true}}, true, true, ""},
		{"second sub wins", Event{Type: "go_around", Severity: "medium", AirportICAO: "KSFO"},
			[]Sub{airport, {ScopeKind: "event_type", ScopeValue: "go_around", MinSeverity: "medium"}}, true, true, ""},
		{"no subs", birdStrike, nil, true, false, ReasonNoMatch},
	}
	for _, c := range cases {
		ok, reason := Eligible(c.ev, c.subs, c.premium)
		if ok != c.ok || reason != c.reason {
			t.Errorf("%s: got %v %q, want %v %q", c.name, ok, reason, c.ok, c.reason)
		}
	}
}

func TestQuiet(t *testing.T) {
	la, _ := time.LoadLocation("America/Los_Angeles")
	q := &Quiet{Start: 22 * time.Hour, End: 7 * time.Hour, Loc: la}
	at := func(h, m int) time.Time { return time.Date(2026, 12, 11, h, m, 0, 0, la) }
	for _, c := range []struct {
		t  time.Time
		in bool
	}{{at(21, 59), false}, {at(22, 0), true}, {at(23, 30), true}, {at(3, 0), true}, {at(6, 59), true}, {at(7, 0), false}, {at(12, 0), false}} {
		if q.Active(c.t) != c.in {
			t.Errorf("%v: active=%v", c.t, !c.in)
		}
	}
	if got := q.Until(at(23, 0)); !got.Equal(time.Date(2026, 12, 12, 7, 0, 0, 0, la)) {
		t.Errorf("until from 23:00 = %v", got)
	}
	if got := q.Until(at(3, 0)); !got.Equal(at(7, 0)) {
		t.Errorf("until from 03:00 = %v", got)
	}
	if got := q.Until(at(12, 0)); !got.Equal(at(12, 0)) {
		t.Errorf("not active: %v", got)
	}
	day := &Quiet{Start: 9 * time.Hour, End: 17 * time.Hour, Loc: la}
	if !day.Active(at(9, 0)) || day.Active(at(17, 0)) {
		t.Error("same-day window")
	}
	var none *Quiet
	if none.Active(at(3, 0)) || (&Quiet{Start: time.Hour, End: time.Hour}).Active(at(1, 0)) {
		t.Error("nil and empty windows are never active")
	}
	devs := []Device{{Token: "a", Quiet: q}, {Token: "b", Quiet: &Quiet{Start: 22 * time.Hour, End: 6 * time.Hour, Loc: la}}}
	if len(Deliverable(devs, at(3, 0))) != 0 || len(Deliverable(devs, at(6, 30))) != 1 || len(Deliverable(devs, at(12, 0))) != 2 {
		t.Error("deliverable")
	}
	if got := QuietUntil(devs, at(3, 0)); !got.Equal(at(6, 0)) {
		t.Errorf("quiet until = %v", got)
	}
}

func TestParseClock(t *testing.T) {
	for in, want := range map[string]time.Duration{"22:00": 22 * time.Hour, "07:30:00": 7*time.Hour + 30*time.Minute, "00:00": 0, "24:00": 24 * time.Hour} {
		if got, err := ParseClock(in); err != nil || got != want {
			t.Errorf("%s: %v %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "7", "25:00", "12:60", "24:01"} {
		if _, err := ParseClock(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestZonesAndDay(t *testing.T) {
	if UserZone("Asia/Kolkata", nil, "US").String() != "Asia/Kolkata" {
		t.Error("pref zone wins")
	}
	if UserZone("Not/AZone", []string{"", "Europe/London"}, "US").String() != "Europe/London" {
		t.Error("device zone next")
	}
	if UserZone("", nil, "CA").String() != "America/Toronto" || UserZone("", nil, "XX") != time.UTC {
		t.Error("market default, then UTC")
	}
	// 02:00 UTC on 12 Dec is still 11 Dec in New York.
	now := time.Date(2026, 12, 12, 2, 0, 0, 0, time.UTC)
	if d := LocalDay(now, MarketZone("US")); d.Day() != 11 || d.Location() != time.UTC || d.Hour() != 0 {
		t.Errorf("local day %v", d)
	}
	if d := LocalDay(now, MarketZone("IN")); d.Day() != 12 {
		t.Errorf("india day %v", d)
	}
}

func TestCopy(t *testing.T) {
	if EventTitle(birdStrike) != "Bird strike on departure" {
		t.Error(EventTitle(birdStrike))
	}
	if got := EventTitle(Event{Type: "go_around", AirportICAO: "KSFO"}); got != "Go-around at KSFO" {
		t.Error(got)
	}
	body := EventBody(birdStrike)
	if body != "UAL 2209 reported a bird strike climbing out of 28L and is returning. Tap to listen." {
		t.Error(body)
	}
	if strings.Contains(body, birdStrike.Icao24) {
		t.Error("body must never carry the aircraft address")
	}
	long := EventBody(Event{Summary: strings.Repeat("x", 300)})
	if n := len([]rune(long)); n != MaxBody || !strings.HasSuffix(long, "…") {
		t.Errorf("truncate: %d", n)
	}
	if EventLink("squelch", "e1") != "squelch://event/e1" || SubscriptionLink("squelch") != "squelch://settings/subscription" {
		t.Error("links")
	}
	if strings.Contains(EventTitle(birdStrike)+body, "!") {
		t.Error("no exclamation marks")
	}
}

func TestTrial(t *testing.T) {
	ends := time.Date(2026, 12, 16, 16, 34, 12, 0, time.UTC)
	if !ReminderDue(ends).Equal(time.Date(2026, 12, 14, 16, 34, 12, 0, time.UTC)) {
		t.Error("due is 2 days before billing")
	}
	if !ReminderWorthSending(ends, ends.Add(-2*time.Hour)) || ReminderWorthSending(ends, ends.Add(-30*time.Minute)) {
		t.Error("worth sending until an hour before billing")
	}
	la, _ := time.LoadLocation("America/Los_Angeles")
	if got := TrialBody("annual", ends, la); !strings.Contains(got, "annual plan starts on 16 Dec") || strings.Contains(got, "!") {
		t.Error(got)
	}
	if got := TrialTitle("Squelch"); got != "Your Squelch trial ends in 2 days" {
		t.Error(got)
	}
	if got := TrialBody("weird", ends, time.UTC); !strings.Contains(got, "Your subscription starts") {
		t.Error(got)
	}
}

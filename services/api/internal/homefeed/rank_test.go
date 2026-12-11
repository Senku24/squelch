package homefeed

import (
	"math"
	"testing"
	"time"

	contracts "github.com/squelch/squelch/packages/contracts/go"
)

func ev(ap string, sev contracts.EventSeverity, age time.Duration, views int, now time.Time) contracts.Event {
	t := now.Add(-age)
	return contracts.Event{AirportIcao: &ap, Severity: &sev, PublishedAt: &t, ViewCount: &views}
}

func TestScoreFormula(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	c := Context{Now: now}
	e := ev("KJFK", contracts.EventSeverityHigh, 90*time.Minute, 99, now)
	want := math.Exp(-1) * (3 + 0.6*2)
	if got := Score(e, c); math.Abs(got-want) > 1e-9 {
		t.Fatalf("score %v want %v", got, want)
	}
}

func TestProximity(t *testing.T) {
	now := time.Now()
	sfo, oak := Point{37.6189, -122.375}, Point{37.7213, -122.2208}
	c := Context{Now: now, Pinned: map[string]bool{"KSFO": true}, Near: &oak,
		Airports: map[string]Point{"KSFO": sfo, "KOAK": oak, "KJFK": {40.64, -73.78}}}
	if Proximity(ev("KSFO", "low", 0, 0, now), c) != PinnedBoost {
		t.Fatal("pinned")
	}
	if Proximity(ev("KOAK", "low", 0, 0, now), c) != NearBoost {
		t.Fatal("near")
	}
	if Proximity(ev("KJFK", "low", 0, 0, now), c) != 1 {
		t.Fatal("far")
	}
}

func TestRankMaydayOnTop(t *testing.T) {
	now := time.Now()
	evs := []contracts.Event{
		ev("KJFK", contracts.EventSeverityLow, 5*time.Minute, 500, now),
		ev("KORD", contracts.EventSeverityMedium, 2*time.Hour, 50, now),
		ev("KSFO", contracts.EventSeverityHigh, 1*time.Minute, 0, now), // fresh mayday
	}
	out := Rank(evs, Context{Now: now})
	if *out[0].AirportIcao != "KSFO" {
		t.Fatalf("fresh high-severity event must lead, got %s", *out[0].AirportIcao)
	}
}

package httpapi

import (
	"testing"
	"time"

	"github.com/squelch/squelch/services/api/internal/store"
)

func TestParseBBox(t *testing.T) {
	for _, c := range []struct {
		in string
		ok bool
	}{
		{"-122.6,37.4,-122.1,37.8", true},
		{" -122.6 , 37.4 , -122.1 , 37.8 ", true},
		{"-122.1,37.4,-122.6,37.8", false}, // min > max
		{"170,10,-170,20", false},          // antimeridian
		{"-122.6,37.4,-122.1", false},
		{"-122.6,37.4,-122.1,NaN", false},
		{"-190,37.4,-122.1,37.8", false},
		{"a,b,c,d", false},
	} {
		if _, ok := parseBBox(c.in); ok != c.ok {
			t.Errorf("parseBBox(%q) ok=%v, want %v", c.in, ok, c.ok)
		}
	}
}

func TestFirstKind(t *testing.T) {
	for _, c := range []struct {
		aEx, fEx, a, f, cEx, cAny bool
		want                      string
	}{
		{want: "none"},
		{aEx: true, fEx: true, want: "airport"},
		{fEx: true, a: true, want: "flight"},
		{cEx: true, a: true, f: true, want: "center"},
		{a: true, f: true, want: "airport"},
		{f: true, cAny: true, want: "flight"},
		{cAny: true, want: "center"},
	} {
		if got := firstKind(c.aEx, c.fEx, c.a, c.f, c.cEx, c.cAny); got != c.want {
			t.Errorf("firstKind(%+v) = %q, want %q", c, got, c.want)
		}
	}
}

func listen(start time.Time, d time.Duration, tz string) store.Listening {
	l := store.Listening{Start: start, End: start.Add(d)}
	if tz != "" {
		l.TZ = &tz
	}
	return l
}

func TestStreak(t *testing.T) {
	la, _ := time.LoadLocation("America/Los_Angeles")
	day := func(n, hour int) time.Time { return time.Date(2026, 12, 10+n, hour, 0, 0, 0, la) }
	now := day(0, 20)
	if got := Streak(nil, now, time.UTC); got != 0 {
		t.Fatalf("empty = %d", got)
	}
	three := []store.Listening{
		listen(day(0, 9), 10*time.Minute, "America/Los_Angeles"),
		listen(day(-1, 9), 10*time.Minute, "America/Los_Angeles"),
		listen(day(-2, 9), 10*time.Minute, "America/Los_Angeles"),
		listen(day(-4, 9), 10*time.Minute, "America/Los_Angeles"), // gap on day -3
	}
	if got := Streak(three, now, time.UTC); got != 3 {
		t.Errorf("three days = %d, want 3", got)
	}
	// Today not listened yet: the streak ending yesterday still counts.
	if got := Streak(three[1:], now, time.UTC); got != 2 {
		t.Errorf("ending yesterday = %d, want 2", got)
	}
	// Under the minimum does not count.
	short := []store.Listening{listen(day(0, 9), 2*time.Minute, "America/Los_Angeles")}
	if got := Streak(short, now, time.UTC); got != 0 {
		t.Errorf("short = %d, want 0", got)
	}
	// Local days: 23:00-23:10 LA is the next UTC day; still one LA day each.
	late := []store.Listening{
		listen(day(0, 23), 6*time.Minute, "America/Los_Angeles"),
		listen(day(-1, 23), 6*time.Minute, "America/Los_Angeles"),
	}
	if got := Streak(late, day(0, 23).Add(30*time.Minute), time.UTC); got != 2 {
		t.Errorf("late local = %d, want 2", got)
	}
}

func TestNightOwl(t *testing.T) {
	ny, _ := time.LoadLocation("America/New_York")
	at := func(h, m int) time.Time { return time.Date(2026, 12, 11, h, m, 0, 0, ny) }
	cases := []struct {
		a, b time.Time
		want bool
	}{
		{at(1, 0), at(1, 30), true},
		{at(23, 30), at(23, 59), false},
		{at(23, 30), at(0, 30).AddDate(0, 0, 1), true}, // crosses midnight
		{at(3, 59).Add(30 * time.Second), at(4, 30), false},
		{at(4, 0), at(23, 0), false},
	}
	for _, c := range cases {
		if got := NightOwl(c.a, c.b, ny); got != c.want {
			t.Errorf("NightOwl(%v, %v) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

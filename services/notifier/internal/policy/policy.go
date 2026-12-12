// Package policy is the notifier's pure decision logic (docs/BUSINESS_LOGIC.md §3.3, §5, §6):
// which subscriptions match an event, tier limits, quiet hours, the user's local day for the
// daily cap, trial reminder timing and push copy. No I/O, so it is unit tested exhaustively.
package policy

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Severity rank: low < medium < high. Unknown ranks below low.
func SeverityRank(s string) int {
	switch s {
	case "low":
		return 1
	case "medium":
		return 2
	case "high":
		return 3
	}
	return 0
}

// Event is the part of an events.confirmed payload the notifier uses.
type Event struct {
	ID          string
	Type        string
	Severity    string
	Title       string
	Summary     string
	AirportICAO string
	FeedID      string
	Icao24      string
}

// Sub is one alert_subscription row.
type Sub struct {
	ScopeKind     string // airport | feed | aircraft | event_type
	ScopeValue    string
	MinSeverity   string
	IncludeBanter bool
}

// Matches reports whether the subscription's scope covers the event.
func (s Sub) Matches(ev Event) bool {
	switch s.ScopeKind {
	case "airport":
		return ev.AirportICAO != "" && strings.EqualFold(s.ScopeValue, ev.AirportICAO)
	case "feed":
		return ev.FeedID != "" && strings.EqualFold(s.ScopeValue, ev.FeedID)
	case "aircraft":
		return ev.Icao24 != "" && strings.EqualFold(s.ScopeValue, ev.Icao24)
	case "event_type":
		return s.ScopeValue == ev.Type
	}
	return false
}

// Suppression reasons from Eligible (push_suppressed_total{reason}).
const (
	ReasonHijack   = "hijack"   // never pushed automatically
	ReasonBanter   = "banter"   // banter without include_banter
	ReasonTier     = "tier"     // free: one airport, high severity only
	ReasonSeverity = "severity" // below every matching subscription's min_severity
	ReasonNoMatch  = "no_match"
)

// Eligible decides whether a user with these subscriptions gets a push for ev. premium is the
// user's tier. When not eligible, reason says why (the most specific filter that removed a
// matching subscription).
func Eligible(ev Event, subs []Sub, premium bool) (ok bool, reason string) {
	if ev.Type == "hijack" {
		return false, ReasonHijack
	}
	reason = ReasonNoMatch
	for _, s := range subs {
		if !s.Matches(ev) {
			continue
		}
		// Free tier (§5): alerts for 1 airport, high severity only. The API limits free users to
		// one airport subscription; here only airport-scoped high-severity alerts pass.
		if !premium && (s.ScopeKind != "airport" || ev.Severity != "high") {
			reason = ReasonTier
			continue
		}
		if ev.Type == "banter" {
			if s.IncludeBanter {
				return true, ""
			}
			reason = ReasonBanter
			continue
		}
		if SeverityRank(ev.Severity) >= SeverityRank(s.MinSeverity) && SeverityRank(ev.Severity) > 0 {
			return true, ""
		}
		if reason != ReasonTier && reason != ReasonBanter {
			reason = ReasonSeverity
		}
	}
	return false, reason
}

// Quiet is a daily quiet-hours window in a time zone. Start == End means no quiet hours.
type Quiet struct {
	Start, End time.Duration // since local midnight
	Loc        *time.Location
}

// ParseClock parses "22:00" or "22:00:00" (Postgres time) into a duration since midnight.
func ParseClock(s string) (time.Duration, error) {
	var h, m, sec int
	n, _ := fmt.Sscanf(s, "%d:%d:%d", &h, &m, &sec)
	if n < 2 || h < 0 || h > 24 || m < 0 || m > 59 || sec < 0 || sec > 59 || (h == 24 && (m > 0 || sec > 0)) {
		return 0, fmt.Errorf("bad clock %q", s)
	}
	return time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(sec)*time.Second, nil
}

func sinceMidnight(t time.Time) time.Duration {
	h, m, s := t.Clock()
	return time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(s)*time.Second +
		time.Duration(t.Nanosecond())
}

// Active reports whether now falls inside the window (wrapping past midnight, e.g. 22:00-07:00).
func (q *Quiet) Active(now time.Time) bool {
	if q == nil || q.Start == q.End {
		return false
	}
	loc := q.Loc
	if loc == nil {
		loc = time.UTC
	}
	t := sinceMidnight(now.In(loc))
	if q.Start < q.End {
		return t >= q.Start && t < q.End
	}
	return t >= q.Start || t < q.End
}

// Until returns the first instant at or after now when the window is over (now if not active).
func (q *Quiet) Until(now time.Time) time.Time {
	if !q.Active(now) {
		return now
	}
	loc := q.Loc
	if loc == nil {
		loc = time.UTC
	}
	l := now.In(loc)
	y, mo, d := l.Date()
	end := time.Date(y, mo, d, 0, 0, 0, 0, loc).Add(q.End)
	if !end.After(l) {
		end = time.Date(y, mo, d+1, 0, 0, 0, 0, loc).Add(q.End)
	}
	return end
}

// Device is one push_token with its effective quiet hours.
type Device struct {
	Token    string
	Platform string // ios | android
	Quiet    *Quiet
}

// Deliverable returns the devices outside their quiet hours at now.
func Deliverable(devs []Device, now time.Time) []Device {
	var out []Device
	for _, d := range devs {
		if !d.Quiet.Active(now) {
			out = append(out, d)
		}
	}
	return out
}

// QuietUntil is the earliest time any device leaves quiet hours (now if one is deliverable).
func QuietUntil(devs []Device, now time.Time) time.Time {
	var best time.Time
	for _, d := range devs {
		u := d.Quiet.Until(now)
		if best.IsZero() || u.Before(best) {
			best = u
		}
	}
	if best.IsZero() {
		return now
	}
	return best
}

// MarketZone is the default zone of a market when the user gave none (the most populous zone).
func MarketZone(market string) *time.Location {
	name := map[string]string{"US": "America/New_York", "CA": "America/Toronto", "UK": "Europe/London", "IN": "Asia/Kolkata"}[market]
	if name == "" {
		return time.UTC
	}
	return LoadZone(name, time.UTC)
}

// LoadZone loads an IANA zone, returning def for empty or unknown names.
func LoadZone(name string, def *time.Location) *time.Location {
	name = strings.TrimSpace(name)
	if name == "" {
		return def
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return def
	}
	return loc
}

// UserZone picks the zone that defines the user's day for the daily cap: notification_pref.tz,
// else the first device zone, else the market default, else UTC.
func UserZone(prefTZ string, deviceTZs []string, market string) *time.Location {
	if loc := LoadZone(prefTZ, nil); loc != nil {
		return loc
	}
	for _, tz := range deviceTZs {
		if loc := LoadZone(tz, nil); loc != nil {
			return loc
		}
	}
	return MarketZone(market)
}

// LocalDay is the user's calendar day at now, as a UTC-midnight time (a Postgres date).
func LocalDay(now time.Time, loc *time.Location) time.Time {
	y, m, d := now.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// Push copy limits: APNs and FCM truncate long alerts; keep titles short and bodies to one line.
const (
	MaxTitle = 70
	MaxBody  = 178
)

var typeLabels = map[string]string{
	"emergency": "Emergency", "radio_failure": "Radio failure", "go_around": "Go-around",
	"bird_strike": "Bird strike", "runway_incursion": "Runway incursion", "medical": "Medical emergency",
	"diversion": "Diversion", "tfr": "Airspace restriction", "laser": "Laser strike", "banter": "Banter",
}

// EventTitle is the push title: the classifier's factual title, else "<Type> at <airport>".
func EventTitle(ev Event) string {
	if t := strings.TrimSpace(ev.Title); t != "" {
		return Truncate(t, MaxTitle)
	}
	label := typeLabels[ev.Type]
	if label == "" {
		label = "Event"
	}
	if ev.AirportICAO != "" {
		return Truncate(label+" at "+ev.AirportICAO, MaxTitle)
	}
	return label
}

// EventBody is the push body: the one-line summary plus a call to listen. It never carries the
// aircraft address or registration.
func EventBody(ev Event) string {
	s := strings.TrimSpace(ev.Summary)
	if s == "" {
		return "Tap to listen."
	}
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return Truncate(s+" Tap to listen.", MaxBody)
}

// EventLink is the deep link of an event.
func EventLink(scheme, eventID string) string { return scheme + "://event/" + eventID }

// SubscriptionLink opens Settings > Subscription.
func SubscriptionLink(scheme string) string { return scheme + "://settings/subscription" }

// ReminderLead: the day-5 reminder of a 7-day trial is 2 days before billing (FR-5, §6.5).
const ReminderLead = 48 * time.Hour

// ReminderDue is when the trial reminder should go out.
func ReminderDue(trialEndsAt time.Time) time.Time { return trialEndsAt.Add(-ReminderLead) }

// ReminderWorthSending reports whether a reminder due at due still makes sense at now: the
// trial must end at least an hour from now (a late reminder is still useful; one after billing
// is not).
func ReminderWorthSending(trialEndsAt, now time.Time) bool { return trialEndsAt.Sub(now) >= time.Hour }

var productNames = map[string]string{"monthly": "monthly", "annual": "annual", "student_annual": "student annual"}

// TrialTitle and TrialBody are the day-5 reminder copy (plain, no urgency, BUSINESS_LOGIC §6.8).
func TrialTitle(appName string) string {
	return Truncate("Your "+appName+" trial ends in 2 days", MaxTitle)
}

// TrialBody names the billing date in the user's zone.
func TrialBody(product string, trialEndsAt time.Time, loc *time.Location) string {
	plan := productNames[product]
	if plan == "" {
		plan = "subscription"
	} else {
		plan += " plan"
	}
	day := trialEndsAt.In(loc).Format("2 Jan")
	return Truncate(fmt.Sprintf("Your %s starts on %s and is billed then unless you cancel. You can manage it in Settings.", plan, day), MaxBody)
}

// Truncate cuts s to at most n runes, ending with an ellipsis when cut.
func Truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimRight(string(r[:n-1]), " ") + "…"
}

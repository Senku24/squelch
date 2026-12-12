package httpapi

import (
	"context"
	"errors"
	"math"
	"net/http"
	"time"
	_ "time/tzdata" // IANA zones for local days (the runtime image has no zoneinfo)

	"github.com/google/uuid"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/api/internal/auth"
	"github.com/squelch/squelch/services/api/internal/market"
	"github.com/squelch/squelch/services/api/internal/problem"
	"github.com/squelch/squelch/services/api/internal/store"
	"github.com/squelch/squelch/services/api/internal/telemetry"
)

// Logbook rules (docs/BUSINESS_LOGIC.md §8, content/stamps.yaml).
const (
	StreakMinimum     = 5 * time.Minute // a streak day needs this much listening (local day)
	maxSession        = 24 * time.Hour
	sessionBackfill   = 30 * 24 * time.Hour // sessions older than this are refused
	streakLookback    = 120 * 24 * time.Hour
	streakSessionsMax = 20_000
	logbookRecent     = 10
	nightOwlEnd       = 4 // 00:00-04:00 local
)

// marketZone is the fallback zone when the app did not report one.
func marketZone(m string) *time.Location {
	name := map[string]string{market.US: "America/New_York", market.CA: "America/Toronto", market.UK: "Europe/London", market.IN: "Asia/Kolkata"}[m]
	if loc, err := time.LoadLocation(name); err == nil && name != "" {
		return loc
	}
	return time.UTC
}

func sessionZone(tz *string, fallback *time.Location) *time.Location {
	if tz != nil && *tz != "" {
		if loc, err := time.LoadLocation(*tz); err == nil {
			return loc
		}
	}
	return fallback
}

// localMinutes splits sessions across local midnights and sums listening per local date
// (YYYY-MM-DD in each session's zone). Overlapping sessions are counted once per instant
// only within the same zone; this is a stamp heuristic, not billing.
func localMinutes(sessions []store.Listening, fallback *time.Location) map[string]time.Duration {
	type span struct{ a, b time.Time }
	byDay := map[string][]span{}
	for _, s := range sessions {
		loc := sessionZone(s.TZ, fallback)
		a, end := s.Start.In(loc), s.End.In(loc)
		for a.Before(end) {
			next := time.Date(a.Year(), a.Month(), a.Day()+1, 0, 0, 0, 0, loc)
			b := end
			if next.Before(b) {
				b = next
			}
			k := a.Format(time.DateOnly)
			byDay[k] = append(byDay[k], span{a, b})
			a = b
		}
	}
	out := map[string]time.Duration{}
	for k, spans := range byDay {
		// merge overlaps
		for i := 1; i < len(spans); i++ {
			for j := i; j > 0 && spans[j].a.Before(spans[j-1].a); j-- {
				spans[j], spans[j-1] = spans[j-1], spans[j]
			}
		}
		var total time.Duration
		cur := spans[0]
		for _, sp := range spans[1:] {
			if sp.a.After(cur.b) {
				total += cur.b.Sub(cur.a)
				cur = sp
			} else if sp.b.After(cur.b) {
				cur.b = sp.b
			}
		}
		out[k] = total + cur.b.Sub(cur.a)
	}
	return out
}

// Streak is the number of consecutive local days, ending today or yesterday (today may still
// be in progress), with at least StreakMinimum of listening. "Today" is in the zone of the
// newest session.
func Streak(sessions []store.Listening, now time.Time, fallback *time.Location) int {
	if len(sessions) == 0 {
		return 0
	}
	newest := sessions[0]
	for _, s := range sessions {
		if s.Start.After(newest.Start) {
			newest = s
		}
	}
	loc := sessionZone(newest.TZ, fallback)
	mins := localMinutes(sessions, fallback)
	day := now.In(loc)
	day = time.Date(day.Year(), day.Month(), day.Day(), 12, 0, 0, 0, loc)
	if mins[day.Format(time.DateOnly)] < StreakMinimum {
		day = day.AddDate(0, 0, -1)
	}
	n := 0
	for mins[day.Format(time.DateOnly)] >= StreakMinimum {
		n++
		day = day.AddDate(0, 0, -1)
	}
	return n
}

// NightOwl reports whether [start, end) covers at least one minute between 00:00 and 04:00
// local time.
func NightOwl(start, end time.Time, loc *time.Location) bool {
	a := start.In(loc)
	for d := time.Date(a.Year(), a.Month(), a.Day(), 0, 0, 0, 0, loc); d.Before(end); d = d.AddDate(0, 0, 1) {
		ws, we := d, time.Date(d.Year(), d.Month(), d.Day(), nightOwlEnd, 0, 0, 0, loc)
		lo, hi := start, end
		if ws.After(lo) {
			lo = ws
		}
		if we.Before(hi) {
			hi = we
		}
		if hi.Sub(lo) >= time.Minute {
			return true
		}
	}
	return false
}

func toStamp(st store.StampState) contracts.Stamp {
	var at *time.Time
	if st.AwardedAt != nil {
		at = ptr(st.AwardedAt.UTC())
	}
	return contracts.Stamp{Id: ptr(st.ID), Title: ptr(st.Title), Description: ptr(st.Description), AwardedAt: at, Locked: ptr(st.AwardedAt == nil)}
}

// awardStamps evaluates every stamp the user does not have yet and awards those now earned
// (idempotent per stamp per user). sess is the session just reported, if any. Failures are
// logged: stamps never fail the request. gate_to_gate needs server-side follow history and is
// not awarded yet.
func (s *Server) awardStamps(ctx context.Context, userID string, sess *store.Listening, mkt string) []contracts.Stamp {
	log := s.d.Log.With("component", "logbook")
	states, err := s.d.Store.Stamps(ctx, userID)
	if err != nil {
		log.Warn("stamps not evaluated", "err", err)
		return nil
	}
	now := s.d.Now()
	fallback := marketZone(mkt)
	var sessions []store.Listening
	loadSessions := func() []store.Listening {
		if sessions == nil {
			if sessions, err = s.d.Store.Listenings(ctx, userID, now.Add(-streakLookback), streakSessionsMax); err != nil {
				log.Warn("sessions not loaded", "err", err)
				sessions = []store.Listening{}
			}
		}
		return sessions
	}
	atLeast := func(n int, err error, want int) bool {
		if err != nil {
			log.Warn("stamp rule failed", "err", err)
			return false
		}
		return n >= want
	}
	rules := map[string]func() bool{
		"first_mayday": func() bool { n, err := s.d.Store.EventsHeard(ctx, userID, "emergency"); return atLeast(n, err, 1) },
		"go_around_10": func() bool { n, err := s.d.Store.EventsHeard(ctx, userID, "go_around"); return atLeast(n, err, 10) },
		"night_owl": func() bool {
			return sess != nil && NightOwl(sess.Start, sess.End, sessionZone(sess.TZ, fallback))
		},
		"canuck": func() bool { n, err := s.d.Store.CanadianTowersHeard(ctx, userID); return atLeast(n, err, 3) },
		"heavy_spotter": func() bool {
			n, err := s.d.Store.HeavyTransmissionsHeard(ctx, userID, now.Add(-365*24*time.Hour))
			return atLeast(n, err, 50)
		},
		"streak_7": func() bool { return Streak(loadSessions(), now, fallback) >= 7 },
		"student":  func() bool { n, err := s.d.Store.LessonsCompleted(ctx, userID); return atLeast(n, err, 5) },
	}
	var out []contracts.Stamp
	for _, st := range states {
		rule, ok := rules[st.ID]
		if st.AwardedAt != nil || !ok || !rule() {
			continue
		}
		detail := map[string]any{"rule": st.ID}
		if sess != nil {
			detail["session_id"] = sess.ID
		}
		got, awarded, err := s.d.Store.AwardStamp(ctx, userID, st.ID, detail)
		if err != nil {
			log.Warn("stamp not awarded", "stamp", st.ID, "err", err)
			continue
		}
		if awarded {
			telemetry.StampsAwarded.WithLabelValues(st.ID).Inc()
			out = append(out, toStamp(got))
		}
	}
	return out
}

// PostSessionsListening records a listening session (idempotent on its client id) and
// returns stamps it newly earned.
func (s *Server) PostSessionsListening(w http.ResponseWriter, r *http.Request) {
	var body contracts.PostSessionsListeningJSONBody
	if err := decode(r, &body); err != nil || body.Id == uuid.Nil {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "id, started_at and ended_at are required")
		return
	}
	now := s.d.Now()
	start, end := body.StartedAt.UTC(), body.EndedAt.UTC()
	switch {
	case !end.After(start) || end.Sub(start) > maxSession:
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "ended_at must be after started_at, at most 24 hours later")
		return
	case end.After(now.Add(5*time.Minute)) || start.Before(now.Add(-sessionBackfill)):
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "sessions are reported within 30 days and never in the future")
		return
	}
	var tz *string
	if body.Tz != nil && *body.Tz != "" {
		if _, err := time.LoadLocation(*body.Tz); err != nil || len(*body.Tz) > 64 {
			problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "tz must be an IANA time zone")
			return
		}
		tz = body.Tz
	}
	ctx := r.Context()
	c := auth.FromContext(ctx)
	l := store.Listening{ID: body.Id.String(), UserID: c.UserID(), Start: start, End: end, TZ: tz}
	if body.FeedId != nil {
		ok, err := s.d.Store.FeedExists(ctx, body.FeedId.String())
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		if !ok {
			problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "unknown feed_id")
			return
		}
		l.FeedID = ptr(body.FeedId.String())
	}
	inserted, err := s.d.Store.InsertListening(ctx, l)
	switch {
	case errors.Is(err, store.ErrConflict):
		problem.Write(w, http.StatusConflict, problem.Conflict, "session id already used")
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	stamps := []contracts.Stamp{}
	if inserted {
		stamps = append(stamps, s.awardStamps(ctx, c.UserID(), &l, c.Market)...)
	}
	writeJSON(w, http.StatusOK, map[string]any{"new_stamps": stamps})
}

// GetMeLogbook returns hours listened, current streak, airports heard, every stamp (locked or
// awarded) and recent published events the user heard.
func (s *Server) GetMeLogbook(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	c := auth.FromContext(ctx)
	hours, airports, err := s.d.Store.ListeningTotals(ctx, c.UserID())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	now := s.d.Now()
	sessions, err := s.d.Store.Listenings(ctx, c.UserID(), now.Add(-streakLookback), streakSessionsMax)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	states, err := s.d.Store.Stamps(ctx, c.UserID())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	events, err := s.d.Store.RecentEventsHeard(ctx, c.UserID(), logbookRecent)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	stamps := make([]contracts.Stamp, 0, len(states))
	for _, st := range states {
		stamps = append(stamps, toStamp(st))
	}
	recent := make([]contracts.Event, 0, len(events))
	for _, e := range events {
		recent = append(recent, logbookEvent(e))
	}
	h := float32(math.Round(hours*100) / 100)
	writeJSON(w, http.StatusOK, contracts.Logbook{HoursListened: &h, StreakDays: ptr(Streak(sessions, now, marketZone(c.Market))),
		AirportsHeard: ptr(airports), Stamps: &stamps, Recent: &recent})
}

func logbookEvent(e store.EventRow) contracts.Event {
	id := uuid.MustParse(e.ID)
	out := contracts.Event{Id: &id, Type: ptr(contracts.EventType(e.Type)), Severity: ptr(contracts.EventSeverity(e.Severity)),
		Status: ptr(contracts.EventStatus(e.Status)), Title: e.Title, Summary: e.Summary, AirportIcao: e.AirportICAO, Icao24: e.Icao24,
		DetectedAt: ptr(e.DetectedAt.UTC()), PublishedAt: e.PublishedAt, ViewCount: ptr(int(e.ViewCount))}
	if e.FeedID != nil {
		f := uuid.MustParse(*e.FeedID)
		out.FeedId = &f
	}
	return out
}

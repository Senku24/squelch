package httpapi

// Alerts (WP10): GET/PUT /v1/alerts and POST /v1/devices/push-token. Free accounts get one
// airport at high severity (docs/BUSINESS_LOGIC.md §5); everything else is premium. The notifier
// reads alert_subscription, alert_preference (daily cap, quiet hours) and push_token.

import (
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/api/internal/auth"
	"github.com/squelch/squelch/services/api/internal/positions"
	"github.com/squelch/squelch/services/api/internal/problem"
	"github.com/squelch/squelch/services/api/internal/store"
)

const (
	maxAlertSubs   = 50
	maxDailyCap    = 20
	maxTokenLen    = 4096
	AlertsUpgrade  = "Premium sends alerts for every airport and every kind of event."
	freeAlertSubs  = 1
	freeAlertLevel = "high"
)

var (
	icaoAirportRe = regexp.MustCompile(`^[A-Z0-9]{3,4}$`)
	hhmmRe        = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
)

// GetAlerts returns the user's subscriptions, daily cap and quiet hours.
func (s *Server) GetAlerts(w http.ResponseWriter, r *http.Request) {
	subs, prefs, err := s.d.Store.Alerts(r.Context(), auth.FromContext(r.Context()).UserID())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]contracts.AlertSubscription, 0, len(subs))
	for _, a := range subs {
		sev := contracts.AlertSubscriptionMinSeverity(a.MinSeverity)
		out = append(out, contracts.AlertSubscription{ScopeKind: contracts.AlertSubscriptionScopeKind(a.ScopeKind), ScopeValue: a.ScopeValue,
			MinSeverity: &sev, IncludeBanter: ptr(a.IncludeBanter)})
	}
	var quiet *contracts.QuietHours
	if prefs.HasQuiet {
		quiet = &contracts.QuietHours{Start: prefs.QuietStart, End: prefs.QuietEnd, Tz: prefs.TZ}
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscriptions": out, "daily_cap": prefs.DailyCap, "quiet_hours": quiet})
}

// PutAlerts replaces subscriptions and/or preferences (omitted fields stay as they are).
func (s *Server) PutAlerts(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	// quiet_hours: absent leaves it, null clears it, an object sets it.
	var raw map[string]any
	var body contracts.PutAlertsJSONBody
	if err := decodeTwice(r, &body, &raw); err != nil {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "body must be {subscriptions?, daily_cap?, quiet_hours?}")
		return
	}
	userID := auth.FromContext(ctx).UserID()
	u := store.AlertUpdate{DailyCap: body.DailyCap}
	if body.DailyCap != nil && (*body.DailyCap < 0 || *body.DailyCap > maxDailyCap) {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "daily_cap must be 0..20")
		return
	}
	if _, ok := raw["quiet_hours"]; ok {
		u.SetQuiet = true
		if q := body.QuietHours; q != nil && (q.Start != nil || q.End != nil) {
			if q.Start == nil || q.End == nil || !hhmmRe.MatchString(*q.Start) || !hhmmRe.MatchString(*q.End) {
				problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "quiet_hours needs start and end as HH:MM")
				return
			}
			tz := "UTC"
			if q.Tz != nil && *q.Tz != "" {
				tz = *q.Tz
			}
			if _, err := time.LoadLocation(tz); err != nil || len(tz) > 64 {
				problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "quiet_hours.tz must be an IANA time zone")
				return
			}
			u.QuietStart, u.QuietEnd, u.TZ = q.Start, q.End, &tz
		}
	}
	if body.Subscriptions != nil {
		subs, msg, ok := s.validateSubs(r, *body.Subscriptions)
		if !ok {
			problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, msg)
			return
		}
		tier, err := s.d.Store.TierFor(ctx, userID)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		if !tier.Premium && !freeAlertsOK(subs) {
			problem.New(http.StatusPaymentRequired, problem.UpgradeRequired, "free alerts cover one airport at high severity").WithUpgrade(AlertsUpgrade).Write(w)
			return
		}
		u.Subs = &subs
	}
	if err := s.d.Store.SaveAlerts(ctx, userID, u); err != nil {
		s.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// freeAlertsOK: at most one airport subscription, high severity, no banter.
func freeAlertsOK(subs []store.AlertSub) bool {
	if len(subs) > freeAlertSubs {
		return false
	}
	for _, a := range subs {
		if a.ScopeKind != "airport" || a.MinSeverity != freeAlertLevel || a.IncludeBanter {
			return false
		}
	}
	return true
}

func (s *Server) validateSubs(r *http.Request, in []contracts.AlertSubscription) ([]store.AlertSub, string, bool) {
	if len(in) > maxAlertSubs {
		return nil, "at most 50 subscriptions", false
	}
	ctx := r.Context()
	seen := map[string]bool{}
	out := make([]store.AlertSub, 0, len(in))
	for _, a := range in {
		v := strings.TrimSpace(a.ScopeValue)
		switch a.ScopeKind {
		case contracts.AlertSubscriptionScopeKindAirport:
			v = strings.ToUpper(v)
			if !icaoAirportRe.MatchString(v) {
				return nil, "airport scope_value must be an ICAO code", false
			}
			ok, err := s.d.Store.AirportExists(ctx, v)
			if err != nil || !ok {
				return nil, "unknown airport " + v, false
			}
		case contracts.AlertSubscriptionScopeKindFeed:
			id, err := uuid.Parse(v)
			if err != nil {
				return nil, "feed scope_value must be a feed id", false
			}
			v = id.String()
		case contracts.AlertSubscriptionScopeKindAircraft:
			v = strings.ToLower(v)
			if !positions.ValidICAO(v) {
				return nil, "aircraft scope_value must be an icao24", false
			}
			// Blocked (LADD/owner opt-out) aircraft cannot be watched; same answer as unknown.
			if blocked, err := s.d.Store.AircraftBlocked(ctx, v); err != nil || blocked {
				return nil, "unknown aircraft", false
			}
		case contracts.AlertSubscriptionScopeKindEventType:
			if !contracts.EventType(v).Valid() {
				return nil, "event_type scope_value must be an event type", false
			}
		default:
			return nil, "scope_kind must be airport, feed, aircraft or event_type", false
		}
		sev := freeAlertLevel
		if a.MinSeverity != nil {
			if !a.MinSeverity.Valid() {
				return nil, "min_severity must be low, medium or high", false
			}
			sev = string(*a.MinSeverity)
		}
		k := string(a.ScopeKind) + ":" + v
		if seen[k] {
			return nil, "duplicate subscription " + k, false
		}
		seen[k] = true
		out = append(out, store.AlertSub{ScopeKind: string(a.ScopeKind), ScopeValue: v, MinSeverity: sev, IncludeBanter: a.IncludeBanter != nil && *a.IncludeBanter})
	}
	return out, "", true
}

// PostDevicesPushToken registers an APNs (ios) or FCM (android) token for the user.
func (s *Server) PostDevicesPushToken(w http.ResponseWriter, r *http.Request) {
	var body contracts.PostDevicesPushTokenJSONBody
	if err := decode(r, &body); err != nil {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "body must be {token, platform}")
		return
	}
	body.Token = strings.TrimSpace(body.Token)
	if body.Platform != "ios" && body.Platform != "android" {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "platform must be ios or android")
		return
	}
	if body.Token == "" || len(body.Token) > maxTokenLen || !utf8.ValidString(body.Token) || strings.ContainsAny(body.Token, " \t\r\n") {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "token is required")
		return
	}
	if err := s.d.Store.SavePushToken(r.Context(), auth.FromContext(r.Context()).UserID(), body.Token, string(body.Platform)); err != nil {
		s.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

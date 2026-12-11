package httpapi

// Admin endpoints (WP10 review queue, WP15-style kill switch and legal status, flags). Auth is a
// separate SSO principal (auth.AdminVerifier), never the app session. Reviewers may only use
// /admin/review*; admin implies reviewer. Every mutation is written to audit_log by the store.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/prometheus/client_golang/prometheus"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/api/internal/auth"
	"github.com/squelch/squelch/services/api/internal/problem"
	"github.com/squelch/squelch/services/api/internal/store"
)

const (
	adminPrefix     = "/v1/admin/"
	codeForbidden   = "forbidden"
	reviewLimitMax  = 200
	reviewLimitDef  = 50
	maxTitleRunes   = 70
	maxNoteRunes    = 2000
	maxReasonRunes  = 500
	maxFlagValueLen = 16 << 10
)

var (
	mReviewDecisions = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "event_review_decisions_total",
		Help: "Human review decisions on events by decision."}, []string{"decision"})
	mAdminActions = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "admin_actions_total",
		Help: "Admin mutations by action and result."}, []string{"action", "result"})
	flagKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_.]{0,63}$`)
)

// AdminMetrics returns the admin collectors for registration.
func AdminMetrics() []prometheus.Collector {
	return []prometheus.Collector{mReviewDecisions, mAdminActions}
}

func isAdminPath(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, adminPrefix) }

// adminAuthenticate verifies the SSO token and the role for the path.
func (s *Server) adminAuthenticate(w http.ResponseWriter, r *http.Request, next http.Handler) {
	if s.d.Admin == nil || !s.d.Admin.Enabled() {
		problem.Write(w, http.StatusUnauthorized, problem.Unauthorized, "admin sign-in is not configured")
		return
	}
	tok := auth.Bearer(r)
	if tok == "" {
		problem.Write(w, http.StatusUnauthorized, problem.Unauthorized, "admin SSO token required")
		return
	}
	p, err := s.d.Admin.Verify(r.Context(), tok)
	if err != nil {
		s.d.Log.Info("admin token refused", "err", err)
		problem.Write(w, http.StatusUnauthorized, problem.Unauthorized, "admin token invalid or expired; sign in again")
		return
	}
	reviewPath := strings.HasPrefix(r.URL.Path, adminPrefix+"review")
	switch {
	case p.Has(auth.RoleAdmin):
	case reviewPath && p.Has(auth.RoleReviewer):
	default:
		problem.Write(w, http.StatusForbidden, codeForbidden, "your role does not allow this")
		return
	}
	if err := s.d.Store.UpsertPrincipal(r.Context(), p.ID.String(), p.Issuer, p.Subject, p.Email, p.Roles); err != nil {
		s.internalError(w, r, err)
		return
	}
	next.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), p)))
}

func principal(r *http.Request) *auth.Principal { return auth.PrincipalFrom(r.Context()) }

func (s *Server) adminLog(r *http.Request, action string, attrs ...any) {
	p := principal(r)
	s.d.Log.Info("admin action", append([]any{"action", action, "actor_id", p.ID.String(), "dev", p.Dev}, attrs...)...)
}

// ---- review queue

// GetAdminReview lists events awaiting a human, oldest request first.
func (s *Server) GetAdminReview(w http.ResponseWriter, r *http.Request, params contracts.GetAdminReviewParams) {
	limit := reviewLimitDef
	if params.Limit != nil {
		if *params.Limit < 1 || *params.Limit > reviewLimitMax {
			problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "limit must be 1..200")
			return
		}
		limit = *params.Limit
	}
	evs, err := s.d.Store.ReviewQueue(r.Context(), limit)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if evs == nil {
		evs = []contracts.Event{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": evs})
}

// PostAdminReviewEventId approves (publishes) or rejects an event.
func (s *Server) PostAdminReviewEventId(w http.ResponseWriter, r *http.Request, eventID openapi_types.UUID) {
	var body contracts.PostAdminReviewEventIdJSONBody
	if err := decode(r, &body); err != nil {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "body must be {decision, title?, note?}")
		return
	}
	var confirm bool
	switch body.Decision {
	case "confirm", "approve":
		confirm = true
	case "reject":
	default:
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "decision must be confirm or reject")
		return
	}
	if body.Title != nil {
		t := strings.TrimSpace(*body.Title)
		if t == "" || utf8.RuneCountInString(t) > maxTitleRunes {
			problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "title must be 1..70 characters")
			return
		}
		body.Title = &t
	}
	if body.Note != nil && utf8.RuneCountInString(*body.Note) > maxNoteRunes {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "note is at most 2000 characters")
		return
	}
	p := principal(r)
	ev, err := s.d.Store.DecideReview(r.Context(), store.ReviewDecision{EventID: eventID.String(), ReviewerID: p.ID.String(),
		Confirm: confirm, Title: body.Title, Note: body.Note, Topic: contracts.TopicNameEventsConfirmed})
	switch {
	case errors.Is(err, store.ErrNotFound):
		problem.Write(w, http.StatusNotFound, problem.NotFound, "no such event")
		return
	case errors.Is(err, store.ErrConflict):
		problem.Write(w, http.StatusConflict, problem.Conflict, "this event was already decided")
		return
	case errors.Is(err, store.ErrInvalid):
		problem.Write(w, http.StatusUnprocessableEntity, problem.InvalidRequest, "a title is required to publish")
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	decision := "reject"
	if confirm {
		decision = "confirm"
		s.eventPublished(ev) // invalidate the home feed cache on this replica
	}
	mReviewDecisions.WithLabelValues(decision).Inc()
	s.adminLog(r, "event.review", "event_id", eventID.String(), "decision", decision)
	w.WriteHeader(http.StatusNoContent)
}

// ---- feeds, legal status, kill switch

func toAdminFeed(f store.AdminFeed) contracts.AdminFeed {
	base := toFeed(f.Feed)
	st := contracts.AdminFeedStatus(f.State)
	return contracts.AdminFeed{Id: base.Id, Label: f.Label, Kind: contracts.AdminFeedKind(f.Kind), FrequencyMhz: base.FrequencyMhz,
		Market: contracts.Market(f.Market), LegalStatus: contracts.AdminFeedLegalStatus(f.LegalStatus), KillReason: f.KillReason,
		AirportIcao: f.AirportICAO, Facility: base.Facility, Status: &st}
}

// GetAdminFeeds lists every feed with its legal status (including pending and disabled).
func (s *Server) GetAdminFeeds(w http.ResponseWriter, r *http.Request) {
	fs, err := s.d.Store.AdminFeeds(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]contracts.AdminFeed, 0, len(fs))
	for _, f := range fs {
		out = append(out, toAdminFeed(f))
	}
	writeJSON(w, http.StatusOK, map[string]any{"feeds": out})
}

// PutAdminFeedsFeedIdLegalStatus flips a feed's legal status. Only US and CA feeds exist (the
// schema refuses UK/IN feeds); a Canadian feed goes live only with a counsel sign-off ref.
func (s *Server) PutAdminFeedsFeedIdLegalStatus(w http.ResponseWriter, r *http.Request, feedID contracts.FeedId) {
	var body contracts.PutAdminFeedsFeedIdLegalStatusJSONBody
	if err := decode(r, &body); err != nil {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "body must be {legal_status, reason?, legal_signoff_ref?}")
		return
	}
	switch body.LegalStatus {
	case "live", "pending_legal", "disabled":
	default:
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "legal_status must be live, pending_legal or disabled")
		return
	}
	reason, signoff := strings.TrimSpace(deref(body.Reason)), strings.TrimSpace(deref(body.LegalSignoffRef))
	if utf8.RuneCountInString(reason) > maxReasonRunes || utf8.RuneCountInString(signoff) > maxReasonRunes {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "reason and legal_signoff_ref are at most 500 characters")
		return
	}
	changed, err := s.d.Store.SetLegalStatus(r.Context(), store.LegalChange{FeedID: feedID.String(), ActorID: principal(r).ID.String(),
		Status: string(body.LegalStatus), Reason: reason, SignoffRef: signoff})
	switch {
	case errors.Is(err, store.ErrNotFound):
		problem.Write(w, http.StatusNotFound, problem.NotFound, "no such feed")
	case errors.Is(err, store.ErrMarketRestricted):
		mAdminActions.WithLabelValues("feed.legal_status", "market_restricted").Inc()
		problem.Write(w, http.StatusConflict, problem.MarketRestricted, "live audio exists only for US and Canadian feeds")
	case errors.Is(err, store.ErrSignoffRequired):
		problem.Write(w, http.StatusUnprocessableEntity, problem.InvalidRequest, "a Canadian feed needs legal_signoff_ref to go live")
	case errors.Is(err, store.ErrReasonRequired):
		problem.Write(w, http.StatusUnprocessableEntity, problem.InvalidRequest, "a reason is required to disable a feed")
	case err != nil:
		s.internalError(w, r, err)
	default:
		res := "unchanged"
		if changed {
			res = "ok"
			s.adminLog(r, "feed.legal_status", "feed_id", feedID.String(), "legal_status", body.LegalStatus)
		}
		mAdminActions.WithLabelValues("feed.legal_status", res).Inc()
		w.WriteHeader(http.StatusNoContent)
	}
}

// PostAdminKillSwitch disables every feed of a feed, facility or market at once. Playback
// stops within 60 s: the relay re-reads legal_status every 10 s, the gateway every 15 s.
func (s *Server) PostAdminKillSwitch(w http.ResponseWriter, r *http.Request) {
	var body contracts.PostAdminKillSwitchJSONBody
	if err := decode(r, &body); err != nil {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "body must be {scope, target, reason}")
		return
	}
	body.Target, body.Reason = strings.TrimSpace(body.Target), strings.TrimSpace(body.Reason)
	switch body.Scope {
	case "feed", "facility", "market":
	default:
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "scope must be feed, facility or market")
		return
	}
	if body.Target == "" || body.Reason == "" || utf8.RuneCountInString(body.Reason) > maxReasonRunes {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "target and reason (at most 500 characters) are required")
		return
	}
	ids, err := s.d.Store.KillSwitch(r.Context(), principal(r).ID.String(), string(body.Scope), body.Target, body.Reason)
	switch {
	case errors.Is(err, store.ErrNotFound):
		problem.Write(w, http.StatusNotFound, problem.NotFound, "nothing matches that target")
		return
	case errors.Is(err, store.ErrReasonRequired):
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "a reason is required")
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if u, err := uuid.Parse(id); err == nil {
			out = append(out, u)
		}
	}
	mAdminActions.WithLabelValues("killswitch."+string(body.Scope), "ok").Inc()
	s.adminLog(r, "killswitch", "scope", body.Scope, "target", body.Target, "disabled", len(out))
	writeJSON(w, http.StatusOK, map[string]any{"disabled_feed_ids": out})
}

// ---- flags

// GetAdminFlags lists every remote-config flag.
func (s *Server) GetAdminFlags(w http.ResponseWriter, r *http.Request) {
	rows, err := s.d.Store.AdminFlags(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]contracts.AdminFlag, 0, len(rows))
	for _, f := range rows {
		var v any
		_ = json.Unmarshal(f.Value, &v)
		af := contracts.AdminFlag{Key: f.Key, Value: v, UpdatedAt: ptr(f.UpdatedAt.UTC())}
		if f.UpdatedBy != nil {
			if u, err := uuid.Parse(*f.UpdatedBy); err == nil {
				af.UpdatedBy = &u
			}
		}
		out = append(out, af)
	}
	writeJSON(w, http.StatusOK, map[string]any{"flags": out})
}

// PutAdminFlagsKey sets one flag's JSON value.
func (s *Server) PutAdminFlagsKey(w http.ResponseWriter, r *http.Request, key string) {
	if !flagKeyRe.MatchString(key) {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "flag key must match ^[a-z][a-z0-9_.]{0,63}$")
		return
	}
	var body struct {
		Value json.RawMessage `json:"value"`
	}
	if err := decode(r, &body); err != nil || len(body.Value) == 0 {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "body must be {value}")
		return
	}
	if len(body.Value) > maxFlagValueLen {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, fmt.Sprintf("value is at most %d bytes", maxFlagValueLen))
		return
	}
	if err := s.d.Store.SetFlag(r.Context(), principal(r).ID.String(), key, body.Value); err != nil {
		s.internalError(w, r, err)
		return
	}
	mAdminActions.WithLabelValues("flag.set", "ok").Inc()
	s.adminLog(r, "flag.set", "key", key)
	w.WriteHeader(http.StatusNoContent)
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// decodeTwice decodes the body into a typed value and a raw map (to tell absent from null).
func decodeTwice(r *http.Request, typed any, raw *map[string]any) error {
	var buf json.RawMessage
	if err := decode(r, &buf); err != nil {
		return err
	}
	if err := json.Unmarshal(buf, raw); err != nil {
		return err
	}
	return json.Unmarshal(buf, typed)
}

package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"github.com/squelch/squelch/services/api/internal/auth"
	"github.com/squelch/squelch/services/api/internal/problem"
	"github.com/squelch/squelch/services/api/internal/store"
	"github.com/squelch/squelch/services/api/internal/telemetry"
)

// userHash is the log-safe user identifier (docs/BACKEND.md §7 user_hash).
func userHash(id string) string {
	h := sha256.Sum256([]byte("squelch-user:" + id))
	return hex.EncodeToString(h[:8])
}

// DeleteMe deletes the caller's account and personal data (PIPEDA, UK GDPR, India DPDP):
// clips (rows now, objects best effort now and by the orphan sweep within 72 h), alerts, push
// tokens, lesson progress, listening history, stamps, airport votes and replay counters are
// erased and every refresh token is revoked; the account row is anonymised. Entitlement rows
// are financial records retained for tax law, unlinked from the device and account. Access
// tokens already issued expire within their 15-minute lifetime and every endpoint that loads
// the account answers 401. Idempotent: repeating it is 202 with nothing left to do.
func (s *Server) DeleteMe(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := auth.FromContext(ctx).UserID()
	d, err := s.d.Store.DeleteUser(ctx, userID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		telemetry.PrivacyRequests.WithLabelValues("delete", "unknown").Inc()
		w.WriteHeader(http.StatusAccepted)
		return
	case err != nil:
		telemetry.PrivacyRequests.WithLabelValues("delete", "error").Inc()
		s.internalError(w, r, err)
		return
	}
	result := "deleted"
	if d.AlreadyDeleted {
		result = "repeat"
	}
	telemetry.PrivacyRequests.WithLabelValues("delete", result).Inc()
	s.d.Log.Info("account deleted", "component", "privacy", "user_hash", userHash(userID), "repeat", d.AlreadyDeleted,
		"rows", d.Counts, "entitlements_retained", d.Entitlements, "objects", len(d.ObjectURIs))
	if s.d.Objects != nil && len(d.ObjectURIs) > 0 {
		keys := make([]string, 0, len(d.ObjectURIs))
		for _, u := range d.ObjectURIs {
			if k, err := s.d.Objects.Key(u); err == nil {
				keys = append(keys, k)
			}
		}
		go func() { // the retention orphan sweep removes anything this misses
			c, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			defer cancel()
			if _, err := s.d.Objects.Remove(c, keys); err != nil {
				s.d.Log.Warn("clip objects not deleted; orphan sweep will", "component", "privacy", "err", err)
			}
		}()
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) export(w http.ResponseWriter, r *http.Request, status int) {
	ctx := r.Context()
	userID := auth.FromContext(ctx).UserID()
	data, err := s.d.Store.ExportUser(ctx, userID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		telemetry.PrivacyRequests.WithLabelValues("export", "unknown").Inc()
		problem.Write(w, http.StatusNotFound, problem.NotFound, "no account")
		return
	case err != nil:
		telemetry.PrivacyRequests.WithLabelValues("export", "error").Inc()
		s.internalError(w, r, err)
		return
	}
	data["generated_at"] = s.d.Now().UTC()
	data["retention"] = map[string]string{
		"audio":        "Radio audio is kept 30 days.",
		"positions":    "Aircraft positions are kept 30 days at full detail, then as 1-minute summaries.",
		"clips":        "Clips expire after 30 days (90 days for premium).",
		"entitlements": "Purchase records are kept as tax law requires, even after account deletion.",
	}
	telemetry.PrivacyRequests.WithLabelValues("export", "ok").Inc()
	s.d.Log.Info("data export", "component", "privacy", "user_hash", userHash(userID))
	w.Header().Set("Content-Disposition", `attachment; filename="data-export.json"`)
	writeJSON(w, status, data)
}

// GetMeExport returns every row held about the caller as JSON (data access request).
func (s *Server) GetMeExport(w http.ResponseWriter, r *http.Request) { s.export(w, r, http.StatusOK) }

// PostMeExport is the asynchronous form of the export; the export is small enough to be
// produced inline, so the 202 body carries it.
func (s *Server) PostMeExport(w http.ResponseWriter, r *http.Request) {
	s.export(w, r, http.StatusAccepted)
}

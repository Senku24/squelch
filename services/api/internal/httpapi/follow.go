package httpapi

// Follow + AutoSwitch (WP11): GET /v1/aircraft/{icao24}/follow and /log. Follow is premium;
// a free user gets FollowFreeSeconds per aircraft per day, then 402 with the paywall line.

import (
	"context"
	"net/http"
	"strings"
	"time"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/api/internal/auth"
	"github.com/squelch/squelch/services/api/internal/positions"
	"github.com/squelch/squelch/services/api/internal/problem"
)

// FollowReader is the AutoSwitch engine (follow.Engine).
type FollowReader interface {
	Current(ctx context.Context, icao24 string) (*contracts.FollowState, error)
	Touch(ctx context.Context, icao24 ...string)
}

// FreeFollowMeter meters the free follow allowance (follow.FreeGate).
type FreeFollowMeter interface {
	Remaining(ctx context.Context, userID, icao24 string) (time.Duration, error)
}

// Paywall context lines (outcome first, no urgency).
const (
	FollowUpgrade = "Premium keeps following this flight across every frequency."
	LogUpgrade    = "Premium keeps this flight's radio log across every frequency."
	defaultLogAge = 12 * time.Hour
	logLimit      = 500
)

// visibleAircraft normalises the id and hides blocked aircraft (same answer as unknown).
func (s *Server) visibleAircraft(w http.ResponseWriter, r *http.Request, raw string) (string, bool) {
	icao := strings.ToLower(strings.TrimSpace(raw))
	if !positions.ValidICAO(icao) {
		problem.Write(w, http.StatusNotFound, problem.NotFound, "no such aircraft")
		return "", false
	}
	blocked, err := s.d.Store.AircraftBlocked(r.Context(), icao)
	if err != nil {
		s.internalError(w, r, err)
		return "", false
	}
	if blocked {
		problem.Write(w, http.StatusNotFound, problem.NotFound, "no such aircraft")
		return "", false
	}
	return icao, true
}

// GetAircraftIcao24Follow returns the controlling feed and the predicted next feed.
func (s *Server) GetAircraftIcao24Follow(w http.ResponseWriter, r *http.Request, icao24 contracts.Icao24) {
	icao, ok := s.visibleAircraft(w, r, string(icao24))
	if !ok {
		return
	}
	ctx := r.Context()
	userID := auth.FromContext(ctx).UserID()
	tier, err := s.d.Store.TierFor(ctx, userID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !tier.Premium {
		left := time.Duration(0)
		if s.d.FreeFollow != nil {
			if left, err = s.d.FreeFollow.Remaining(ctx, userID, icao); err != nil {
				s.internalError(w, r, err)
				return
			}
		}
		if left <= 0 {
			problem.New(http.StatusPaymentRequired, problem.UpgradeRequired, "free follow has ended for this flight").WithUpgrade(FollowUpgrade).Write(w)
			return
		}
	}
	if s.d.Follow == nil {
		problem.New(http.StatusServiceUnavailable, problem.Unavailable, "follow is not available right now").WithRetryAfter(5 * time.Second).Write(w)
		return
	}
	s.d.Follow.Touch(ctx, icao)
	st, err := s.d.Follow.Current(ctx, icao)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if st == nil {
		problem.Write(w, http.StatusNotFound, problem.NotFound, "this aircraft is not in range right now")
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// GetAircraftIcao24Log returns the aircraft's transmissions across feeds (premium).
func (s *Server) GetAircraftIcao24Log(w http.ResponseWriter, r *http.Request, icao24 contracts.Icao24, params contracts.GetAircraftIcao24LogParams) {
	icao, ok := s.visibleAircraft(w, r, string(icao24))
	if !ok {
		return
	}
	ctx := r.Context()
	tier, err := s.d.Store.TierFor(ctx, auth.FromContext(ctx).UserID())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !tier.Premium {
		problem.New(http.StatusPaymentRequired, problem.UpgradeRequired, "the flight log is a premium feature").WithUpgrade(LogUpgrade).Write(w)
		return
	}
	now := s.d.Now()
	from := now.Add(-defaultLogAge)
	if params.Since != nil {
		from = *params.Since
	}
	if from.After(now) {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "since must be in the past")
		return
	}
	if from.Before(now.Add(-ReplayWindow(tier))) {
		problem.New(http.StatusPaymentRequired, problem.TierWindow, "this log is older than your plan keeps").WithUpgrade(WindowUpgrade(tier)).Write(w)
		return
	}
	txs, err := s.d.Store.AircraftLog(ctx, icao, from, now, logLimit)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	out := make([]contracts.Transmission, 0, len(txs))
	for _, t := range txs {
		out = append(out, s.toTransmission(ctx, t))
	}
	writeJSON(w, http.StatusOK, map[string]any{"transmissions": out})
}


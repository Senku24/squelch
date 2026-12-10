package httpapi

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/api/internal/auth"
	"github.com/squelch/squelch/services/api/internal/problem"
	"github.com/squelch/squelch/services/api/internal/store"
)

const (
	aircraftWindow = 30 * time.Minute // latest position considered for /aircraft/{icao24}
	searchWindow   = 15 * time.Minute // callsigns "live now" for /search
	searchLimit    = 20
)

var icaoRe = regexp.MustCompile(`^[0-9a-f]{6}$`)

// positionsUntil is the newest position the caller may see. Free users see the map on the
// same 60 s delay as their listening (docs/BUSINESS_LOGIC.md §5), so REST never runs ahead of
// the delayed WebSocket view. (The WebSocket's real-time exception near the home airport is
// not applied here: REST lookups are not tied to a map area.)
func (s *Server) positionsUntil(r *http.Request) (time.Time, error) {
	now := s.d.Now()
	t, err := s.d.Store.TierFor(r.Context(), auth.FromContext(r.Context()).UserID())
	if err != nil {
		return now, err
	}
	if t.Premium {
		return now, nil
	}
	return now.Add(-FreeDelaySeconds * time.Second), nil
}

func toAircraft(a store.AircraftInfo) contracts.Aircraft {
	out := contracts.Aircraft{
		Icao24: ptr(a.Icao24), Registration: a.Registration, TypeCode: a.TypeCode, OperatorIcao: a.OperatorICAO,
		// WP11/WP9: flight number, route, AI summary and controlling feed are not known yet.
		FlightNumber: nil, Origin: nil, Destination: nil, Summary: nil, SummaryAt: nil, ControllingFeedId: nil,
	}
	if p := a.Pos; p != nil {
		out.Callsign, out.Phase = p.Callsign, p.Phase
		lat, lon := float32(p.Lat), float32(p.Lon)
		out.Position = &contracts.Position{T: ptr(p.Ts.UTC()), Lat: &lat, Lon: &lon, AltFt: p.AltFt, GsKt: p.GsKt,
			TrackDeg: p.TrackDeg, OnGround: ptr(p.OnGround)}
	}
	return out
}

// GetAircraftIcao24 returns the registry entry with the latest position of the last 30
// minutes. Blocked aircraft (by icao24 or registration) are 404, exactly like unknown ones.
func (s *Server) GetAircraftIcao24(w http.ResponseWriter, r *http.Request, icao24 contracts.Icao24) {
	icao := strings.ToLower(strings.TrimSpace(icao24))
	if !icaoRe.MatchString(icao) {
		problem.Write(w, http.StatusNotFound, problem.NotFound, "no such aircraft")
		return
	}
	until, err := s.positionsUntil(r)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	a, err := s.d.Store.Aircraft(r.Context(), icao, s.d.Now().Add(-aircraftWindow), until)
	switch {
	case errors.Is(err, store.ErrNotFound):
		problem.Write(w, http.StatusNotFound, problem.NotFound, "no such aircraft")
	case err != nil:
		s.internalError(w, r, err)
	default:
		writeJSON(w, http.StatusOK, toAircraft(a))
	}
}

// GetSearch searches flights (icao24, callsign prefix heard in the last 15 minutes,
// registration). Blocked aircraft are never returned.
func (s *Server) GetSearch(w http.ResponseWriter, r *http.Request, params contracts.GetSearchParams) {
	q := strings.Join(strings.Fields(params.Q), "")
	if n := len([]rune(q)); n < 2 || n > 64 {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "q must be 2-64 characters")
		return
	}
	kind := contracts.All
	if params.Type != nil {
		if !params.Type.Valid() {
			problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "type must be all, flights, airports or centers")
			return
		}
		kind = *params.Type
	}
	flights := []contracts.Aircraft{}
	if kind == contracts.All || kind == contracts.Flights {
		until, err := s.positionsUntil(r)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		found, err := s.d.Store.SearchFlights(r.Context(), q, s.d.Now().Add(-searchWindow), until, searchLimit)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		for _, a := range found {
			flights = append(flights, toAircraft(a))
		}
	}
	// WP12: airports/centers with trigram ranking
	writeJSON(w, http.StatusOK, map[string]any{"flights": flights, "airports": []contracts.Airport{}, "centers": []contracts.Facility{}})
}

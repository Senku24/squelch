package httpapi

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/api/internal/auth"
	"github.com/squelch/squelch/services/api/internal/callsign"
	"github.com/squelch/squelch/services/api/internal/market"
	"github.com/squelch/squelch/services/api/internal/problem"
	"github.com/squelch/squelch/services/api/internal/store"
	"github.com/squelch/squelch/services/api/internal/telemetry"
)

const (
	airportSearchLimit = 10
	centerSearchLimit  = 10
)

// GetSearch searches flights, airports and centers (docs/BUSINESS_LOGIC.md §9). Within each
// list the best match is first; across lists the rank is exact ICAO/IATA airport -> exact
// callsign or flight number live now -> tail number -> name/city similarity -> ARTCC.
//   - flights: icao24, exact callsign heard in the last 15 minutes (flight numbers and
//     telephony mapped through the airline table: "UA 574" and "United 574" mean UAL574),
//     registration, then callsign prefix. Blocked aircraft are never returned; free users see
//     positions at least 60 s old.
//   - airports: exact ICAO/IATA, then trigram similarity on name, city and codes.
//   - centers: ARTCC/ACC (and TRACON) by exact ident, then trigram similarity.
func (s *Server) GetSearch(w http.ResponseWriter, r *http.Request, params contracts.GetSearchParams) {
	raw := strings.Join(strings.Fields(params.Q), " ")
	q := strings.ReplaceAll(raw, " ", "")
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
	ctx := r.Context()
	until, err := s.positionsUntil(r)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	since := s.d.Now().Add(-searchWindow)
	flights, airports, centers := []contracts.Aircraft{}, []contracts.Airport{}, []contracts.Facility{}
	var flightTier, airportExact, centerExact bool

	if kind == contracts.All || kind == contracts.Flights {
		dir := s.directory(ctx)
		cs := dir.Candidates(q)
		found, err := s.d.Store.SearchAircraft(ctx, store.FlightQuery{
			Q: strings.ToUpper(q), Callsigns: cs, Registrations: callsign.Registrations(q), Since: since, Until: until, Limit: searchLimit,
		})
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		for _, a := range found {
			out := toAircraft(a)
			if out.Callsign != nil {
				if fn := dir.FlightNumber(*out.Callsign); fn != "" {
					out.FlightNumber = &fn
				}
			}
			flights = append(flights, out)
		}
		if len(found) > 0 {
			first := found[0]
			flightTier = first.Icao24 == strings.ToLower(q) ||
				(first.Pos != nil && first.Pos.Callsign != nil && contains(cs, strings.ToUpper(*first.Pos.Callsign))) ||
				(first.Registration != nil && contains(callsign.Registrations(q), strings.ToUpper(*first.Registration)))
		}
	}
	if kind == contracts.All || kind == contracts.Airports {
		hits, err := s.d.Store.SearchAirports(ctx, raw, until.Add(-airborneWindow), until, airportSearchLimit)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		for _, h := range hits {
			lat, lon := float32(h.Lat), float32(h.Lon)
			airports = append(airports, contracts.Airport{Icao: ptr(h.ICAO), Iata: h.IATA, Name: ptr(h.Name), City: ptr(h.City),
				Market: ptr(contracts.Market(h.Market)), Lat: &lat, Lon: &lon,
				HasAudio: ptr(h.HasAudio && market.LocalAudio(h.Market)), AircraftInAir: ptr(h.InAir)})
		}
		airportExact = len(hits) > 0 && hits[0].Exact
	}
	if kind == contracts.All || kind == contracts.Centers {
		hits, err := s.d.Store.SearchCenters(ctx, raw, centerSearchLimit)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		for _, h := range hits {
			id := uuid.MustParse(h.ID)
			centers = append(centers, contracts.Facility{Id: &id, Kind: ptr(contracts.FacilityKind(h.Kind)), Ident: ptr(h.Ident), Name: ptr(h.Name)})
		}
		centerExact = len(hits) > 0 && hits[0].Exact
	}
	first := firstKind(airportExact, flightTier, len(airports) > 0, len(flights) > 0, centerExact, len(centers) > 0)
	telemetry.Searches.WithLabelValues(first).Inc()
	writeJSON(w, http.StatusOK, map[string]any{"flights": flights, "airports": airports, "centers": centers, "best": first})
}

// airborneWindow counts aircraft seen in the last minute for Airport.aircraft_in_air.
const airborneWindow = 60 * time.Second

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// firstKind applies the §9 cross-list rank and names the list holding the best result
// (flight | airport | center | none). Exact ICAO/IATA airport, then exact flight (callsign,
// flight number, icao24 or tail), then a similar airport, then a callsign prefix, then centers;
// an exact center ident outranks only similarity matches.
func firstKind(airportExact, flightExact, anyAirport, anyFlight, centerExact, anyCenter bool) string {
	switch {
	case airportExact:
		return "airport"
	case flightExact:
		return "flight"
	case centerExact:
		return "center"
	case anyAirport:
		return "airport"
	case anyFlight:
		return "flight"
	case anyCenter:
		return "center"
	}
	return "none"
}

// ---- airport requests (WP12)

var (
	airportCodeRe = regexp.MustCompile(`^[A-Z0-9]{3,4}$`)
	// US and Canadian ICAO location indicators (K: CONUS, P: Alaska/Pacific, C: Canada, TJ/TI: PR/USVI).
	northAmericaICAO = regexp.MustCompile(`^(K[A-Z0-9]{3}|P[A-Z]{3}|C[A-Z0-9]{3}|T[JI][A-Z]{2})$`)
)

// PostAirportRequests records the caller's vote for live audio at an airport (one per user;
// repeats are no-ops). Live audio may only exist for US and Canadian airports
// (docs/MARKETS_AND_LEGAL.md), so votes for UK and Indian airports are refused.
func (s *Server) PostAirportRequests(w http.ResponseWriter, r *http.Request) {
	var body contracts.PostAirportRequestsJSONBody
	if err := decode(r, &body); err != nil {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "airport_icao is required")
		return
	}
	code := strings.ToUpper(strings.TrimSpace(body.AirportIcao))
	if !airportCodeRe.MatchString(code) {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "airport_icao must be an ICAO (or IATA) code")
		return
	}
	ctx := r.Context()
	icao, mkt, err := s.d.Store.AirportMarket(ctx, code)
	switch {
	case errors.Is(err, store.ErrNotFound):
		if !northAmericaICAO.MatchString(code) {
			problem.Write(w, http.StatusUnprocessableEntity, problem.MarketRestricted, "live audio can only be requested for US and Canadian airports")
			return
		}
		icao = code
	case err != nil:
		s.internalError(w, r, err)
		return
	case !market.LocalAudio(mkt):
		problem.Write(w, http.StatusUnprocessableEntity, problem.MarketRestricted, "local law does not allow live ATC audio for this airport")
		return
	}
	if err := s.d.Store.VoteAirport(ctx, auth.FromContext(ctx).UserID(), icao); err != nil {
		s.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// GetAirportRequests returns vote counts (top 50, or one airport).
func (s *Server) GetAirportRequests(w http.ResponseWriter, r *http.Request, params contracts.GetAirportRequestsParams) {
	ctx := r.Context()
	icao := ""
	if params.Airport != nil && strings.TrimSpace(*params.Airport) != "" {
		code := strings.ToUpper(strings.TrimSpace(*params.Airport))
		if !airportCodeRe.MatchString(code) {
			problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "airport must be an ICAO or IATA code")
			return
		}
		icao = code
		if known, _, err := s.d.Store.AirportMarket(ctx, code); err == nil {
			icao = known
		} else if !errors.Is(err, store.ErrNotFound) {
			s.internalError(w, r, err)
			return
		}
	}
	reqs, err := s.d.Store.AirportRequests(ctx, auth.FromContext(ctx).UserID(), icao, 50)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	type item struct {
		AirportICAO string `json:"airport_icao"`
		Votes       int    `json:"votes"`
		Status      string `json:"status"`
		YouVoted    bool   `json:"you_voted"`
	}
	out := make([]item, 0, len(reqs))
	for _, a := range reqs {
		out = append(out, item{a.ICAO, a.Votes, a.Status, a.YouVoted})
	}
	writeJSON(w, http.StatusOK, map[string]any{"requests": out})
}

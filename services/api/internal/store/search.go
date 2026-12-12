package store

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/squelch/squelch/services/api/internal/callsign"
)

// ---- search (WP12)

// Airlines loads the telephony table.
func (p *PG) Airlines(ctx context.Context) ([]callsign.Airline, error) {
	rows, err := p.Pool.Query(ctx, `SELECT icao, coalesce(iata, ''), telephony FROM airline`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (callsign.Airline, error) {
		var a callsign.Airline
		err := r.Scan(&a.ICAO, &a.IATA, &a.Telephony)
		return a, err
	})
}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// FlightQuery is a normalised flight search.
type FlightQuery struct {
	Q             string   // normalised: uppercase, no spaces
	Callsigns     []string // exact callsigns q may mean (q itself, flight number and telephony mapped)
	Registrations []string // registration spellings
	Since, Until  time.Time
	Limit         int
}

// SearchAircraft finds aircraft by icao24 (exact), callsign heard in (Since, Until] (exact
// candidates, then prefix) and registration (exact). Blocked aircraft (icao24 or registration)
// are never returned. Order (docs/BUSINESS_LOGIC.md §9): exact icao24 or exact callsign live
// now, then tail number, then callsign prefix; newest position first within a rank.
func (p *PG) SearchAircraft(ctx context.Context, q FlightQuery) ([]AircraftInfo, error) {
	cs := q.Callsigns
	if cs == nil {
		cs = []string{}
	}
	regs := q.Registrations
	if regs == nil {
		regs = []string{}
	}
	rows, err := p.Pool.Query(ctx, `
		WITH cand AS (
			SELECT icao24 FROM aircraft WHERE icao24 = lower($1) OR upper(registration) = ANY($7)
			UNION
			SELECT DISTINCT icao24 FROM aircraft_position
			WHERE ts > $2 AND ts <= $3
			  AND (icao24 = lower($1) OR upper(callsign) = ANY($6) OR upper(callsign) LIKE $4 || '%' ESCAPE '\')
		)
		SELECT c.icao24, ac.icao24 IS NOT NULL, ac.registration, ac.type_code, ac.operator_icao, `+posCols+`
		FROM cand c
		LEFT JOIN aircraft ac ON ac.icao24 = c.icao24
		LEFT JOIN LATERAL (SELECT * FROM aircraft_position x WHERE x.icao24 = c.icao24 AND x.ts > $2 AND x.ts <= $3
		                   ORDER BY x.ts DESC LIMIT 1) p ON true
		WHERE NOT `+blockedSQL("c.icao24", "ac.registration")+`
		  AND (p.ts IS NOT NULL OR c.icao24 = lower($1) OR upper(ac.registration) = ANY($7))
		ORDER BY CASE WHEN c.icao24 = lower($1) OR upper(p.callsign) = ANY($6) THEN 1
		              WHEN upper(ac.registration) = ANY($7) THEN 2
		              ELSE 3 END,
		         array_position($6::text[], upper(p.callsign)) NULLS LAST,
		         p.ts DESC NULLS LAST, c.icao24
		LIMIT $5`, q.Q, q.Since, q.Until, likeEscape(q.Q), q.Limit, cs, regs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AircraftInfo
	for rows.Next() {
		a, err := scanAircraft(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AirportHit is an airport search result.
type AirportHit struct {
	ICAO, Name, City, Market string
	IATA                     *string
	Lat, Lon                 float64
	Exact                    bool    // ICAO or IATA matched exactly
	Score                    float64 // trigram word similarity
	HasAudio                 bool    // a live feed exists at the airport
	InAir                    int     // airborne aircraft near the airport seen in (inAirSince, until]
}

const airportText = `(a.name || ' ' || a.city || ' ' || coalesce(a.iata, '') || ' ' || a.icao)` // matches airport_name_trgm

// SearchAirports ranks exact ICAO/IATA matches first, then trigram word similarity on name,
// city and codes (airport_name_trgm). raw is the query as typed (spaces kept).
func (p *PG) SearchAirports(ctx context.Context, raw string, inAirSince, until time.Time, limit int) ([]AirportHit, error) {
	raw = strings.TrimSpace(raw)
	code := strings.ToUpper(strings.ReplaceAll(raw, " ", ""))
	rows, err := p.Pool.Query(ctx, `
		SELECT a.icao, a.iata, a.name, a.city, a.market::text, a.lat, a.lon,
		       (a.icao = $2 OR a.iata = $2) AS exact,
		       word_similarity($1, `+airportText+`) AS score,
		       EXISTS (SELECT 1 FROM feed f JOIN facility fa ON fa.id = f.facility_id
		               WHERE fa.airport_icao = a.icao AND f.legal_status = 'live') AS has_audio,
		       (SELECT count(DISTINCT x.icao24) FROM aircraft_position x
		        WHERE x.ts > $4 AND x.ts <= $5 AND NOT x.on_ground
		          AND x.lat BETWEEN a.lat - 0.25 AND a.lat + 0.25 AND x.lon BETWEEN a.lon - 0.33 AND a.lon + 0.33)::int AS in_air
		FROM airport a
		WHERE a.icao = $2 OR a.iata = $2
		   OR $1 <% `+airportText+`
		   OR (char_length($1) >= 3 AND `+airportText+` ILIKE '%' || $3 || '%' ESCAPE '\')
		ORDER BY exact DESC, score DESC, a.icao
		LIMIT $6`, raw, code, likeEscape(raw), inAirSince, until, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (AirportHit, error) {
		var h AirportHit
		err := r.Scan(&h.ICAO, &h.IATA, &h.Name, &h.City, &h.Market, &h.Lat, &h.Lon, &h.Exact, &h.Score, &h.HasAudio, &h.InAir)
		return h, err
	})
}

// FacilityHit is a center (ARTCC, ACC) or approach (TRACON) facility.
type FacilityHit struct {
	ID, Kind, Ident, Name string
	Exact                 bool
	Score                 float64
}

// SearchCenters finds ARTCC, ACC and TRACON facilities by exact ident, then trigram similarity
// on ident and name (facility_name_trgm).
func (p *PG) SearchCenters(ctx context.Context, raw string, limit int) ([]FacilityHit, error) {
	raw = strings.TrimSpace(raw)
	code := strings.ToUpper(strings.ReplaceAll(raw, " ", ""))
	rows, err := p.Pool.Query(ctx, `
		SELECT fa.id::text, fa.kind::text, fa.ident, fa.name, fa.ident = $2 AS exact,
		       word_similarity($1, fa.ident || ' ' || fa.name) AS score
		FROM facility fa
		WHERE fa.kind IN ('artcc', 'acc', 'tracon')
		  AND (fa.ident = $2 OR $1 <% (fa.ident || ' ' || fa.name)
		       OR (char_length($1) >= 3 AND (fa.ident || ' ' || fa.name) ILIKE '%' || $3 || '%' ESCAPE '\'))
		ORDER BY exact DESC, fa.kind IN ('artcc', 'acc') DESC, score DESC, fa.ident
		LIMIT $4`, raw, code, likeEscape(raw), limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (FacilityHit, error) {
		var h FacilityHit
		err := r.Scan(&h.ID, &h.Kind, &h.Ident, &h.Name, &h.Exact, &h.Score)
		return h, err
	})
}

// ---- airport requests (WP12)

// AirportRequest is the vote count for one airport.
type AirportRequest struct {
	ICAO     string
	Votes    int
	Status   string // requested | planned | live
	YouVoted bool
}

// AirportMarket returns the market of a known airport (by ICAO or IATA) and its ICAO;
// ErrNotFound for airports not in the database.
func (p *PG) AirportMarket(ctx context.Context, code string) (icao, market string, err error) {
	err = p.Pool.QueryRow(ctx, `SELECT icao, market::text FROM airport WHERE icao = upper($1) OR iata = upper($1)
		ORDER BY icao = upper($1) DESC LIMIT 1`, code).Scan(&icao, &market)
	if err == pgx.ErrNoRows {
		return "", "", ErrNotFound
	}
	return icao, market, err
}

// VoteAirport records one vote per user per airport (idempotent).
func (p *PG) VoteAirport(ctx context.Context, userID, icao string) error {
	_, err := p.Pool.Exec(ctx, `INSERT INTO airport_request (user_id, airport_icao) VALUES ($1, $2) ON CONFLICT DO NOTHING`, userID, icao)
	return err
}

// AirportRequests returns vote counts, most votes first (or one airport when icao is set).
// Status: live when a live feed exists, planned when a feed exists that is not live yet or the
// airport is in the planned_airports flag, otherwise requested.
func (p *PG) AirportRequests(ctx context.Context, userID, icao string, limit int) ([]AirportRequest, error) {
	rows, err := p.Pool.Query(ctx, `
		WITH counts AS (
			SELECT airport_icao, count(*)::int AS votes, bool_or(user_id = $1) AS you
			FROM airport_request
			WHERE $2 = '' OR airport_icao = $2
			GROUP BY airport_icao
		)
		SELECT c.airport_icao, c.votes,
		       CASE WHEN EXISTS (SELECT 1 FROM feed f JOIN facility fa ON fa.id = f.facility_id
		                         WHERE fa.airport_icao = c.airport_icao AND f.legal_status = 'live') THEN 'live'
		            WHEN EXISTS (SELECT 1 FROM feed f JOIN facility fa ON fa.id = f.facility_id
		                         WHERE fa.airport_icao = c.airport_icao)
		              OR EXISTS (SELECT 1 FROM flag WHERE key = 'planned_airports' AND jsonb_typeof(value) = 'array'
		                         AND value ? c.airport_icao) THEN 'planned'
		            ELSE 'requested' END,
		       c.you
		FROM counts c
		ORDER BY c.votes DESC, c.airport_icao
		LIMIT $3`, userID, icao, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (AirportRequest, error) {
		var a AirportRequest
		err := r.Scan(&a.ICAO, &a.Votes, &a.Status, &a.YouVoted)
		return a, err
	})
}

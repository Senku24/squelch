package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// ---- block list (WP7)

// BlockedICAO returns every blocked icao24: blocked directly, or through its registration.
// Same rule as services/ingest (internal/store BlockedICAO).
func (p *PG) BlockedICAO(ctx context.Context) (map[string]bool, error) {
	rows, err := p.Pool.Query(ctx, `
		SELECT lower(icao24) FROM blocked_aircraft WHERE icao24 IS NOT NULL
		UNION
		SELECT lower(a.icao24) FROM aircraft a JOIN blocked_aircraft b ON b.registration = a.registration`)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// blockedSQL is true when the aircraft aliased ac (icao24 column icaoCol, registration regCol)
// is on the block list.
func blockedSQL(icaoCol, regCol string) string {
	return `(EXISTS (SELECT 1 FROM blocked_aircraft b WHERE lower(b.icao24) = ` + icaoCol + `)
	      OR EXISTS (SELECT 1 FROM blocked_aircraft b WHERE ` + regCol + ` IS NOT NULL AND upper(b.registration) = upper(` + regCol + `)))`
}

// ---- home airport (WP7 positions delay)

// Home is the position of the user's home feed's airport (or facility, for feeds without one).
type Home struct {
	FeedID   *string
	Lat, Lon float64
	HasPoint bool
}

// Home loads the user's home feed and its reference point. ErrNotFound if the user is gone.
func (p *PG) Home(ctx context.Context, userID string) (Home, error) {
	var h Home
	var lat, lon *float64
	var geom []byte
	err := p.Pool.QueryRow(ctx, `
		SELECT u.home_feed_id::text, a.lat, a.lon, fa.geometry_geojson
		FROM app_user u
		LEFT JOIN feed f ON f.id = u.home_feed_id
		LEFT JOIN facility fa ON fa.id = f.facility_id
		LEFT JOIN airport a ON a.icao = fa.airport_icao
		WHERE u.id = $1 AND u.deleted_at IS NULL`, userID).Scan(&h.FeedID, &lat, &lon, &geom)
	if errors.Is(err, pgx.ErrNoRows) {
		return h, ErrNotFound
	}
	if err != nil {
		return h, err
	}
	switch {
	case lat != nil && lon != nil:
		h.Lat, h.Lon, h.HasPoint = *lat, *lon, true
	case len(geom) > 0:
		h.Lat, h.Lon, h.HasPoint = GeometryCenter(geom)
	}
	return h, nil
}

// GeometryCenter returns a reference point for a facility's geometry_geojson: Point
// coordinates, Circle center, or the mean vertex of a Polygon's outer ring.
func GeometryCenter(raw []byte) (lat, lon float64, ok bool) {
	var g struct {
		Type        string          `json:"type"`
		Coordinates json.RawMessage `json:"coordinates"`
		Center      []float64       `json:"center"`
		Features    []struct {
			Geometry json.RawMessage `json:"geometry"`
		} `json:"features"` // FeatureCollection (0006 facility geometry): first feature's center
	}
	if json.Unmarshal(raw, &g) != nil {
		return 0, 0, false
	}
	valid := func(lo, la float64) bool { return la >= -90 && la <= 90 && lo >= -180 && lo <= 180 }
	switch g.Type {
	case "FeatureCollection":
		for _, f := range g.Features {
			if la, lo, ok := GeometryCenter(f.Geometry); ok {
				return la, lo, true
			}
		}
	case "Point":
		var c []float64
		if json.Unmarshal(g.Coordinates, &c) == nil && len(c) >= 2 && valid(c[0], c[1]) {
			return c[1], c[0], true
		}
	case "Circle":
		if len(g.Center) >= 2 && valid(g.Center[0], g.Center[1]) {
			return g.Center[1], g.Center[0], true
		}
	case "Polygon":
		var rings [][][]float64
		if json.Unmarshal(g.Coordinates, &rings) != nil || len(rings) == 0 {
			return 0, 0, false
		}
		ring := rings[0]
		if n := len(ring); n > 1 && len(ring[0]) >= 2 && len(ring[n-1]) >= 2 && ring[0][0] == ring[n-1][0] && ring[0][1] == ring[n-1][1] {
			ring = ring[:n-1] // closing vertex
		}
		var sl, so float64
		var n int
		for _, c := range ring {
			if len(c) >= 2 && valid(c[0], c[1]) {
				so, sl, n = so+c[0], sl+c[1], n+1
			}
		}
		if n > 0 {
			return sl / float64(n), so / float64(n), true
		}
	}
	return 0, 0, false
}

// FeedLegalStatus returns the feed's legal_status (live | pending_legal | disabled).
func (p *PG) FeedLegalStatus(ctx context.Context, feedID string) (string, error) {
	var s string
	err := p.Pool.QueryRow(ctx, `SELECT legal_status::text FROM feed WHERE id = $1`, feedID).Scan(&s)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return s, err
}

// ---- aircraft (WP7)

// PositionRow is a stored fused position.
type PositionRow struct {
	Ts       time.Time
	Lat, Lon float64
	AltFt    *int
	GsKt     *float32
	TrackDeg *float32
	OnGround bool
	Callsign *string
	Phase    *string
}

// AircraftInfo joins the registry with the latest position in a window.
type AircraftInfo struct {
	Icao24       string
	InRegistry   bool
	Registration *string
	TypeCode     *string
	OperatorICAO *string
	Pos          *PositionRow
}

const posCols = `p.ts, p.lat, p.lon, p.alt_ft, p.gs_kt, p.track_deg, p.on_ground, p.callsign, p.phase`

func scanAircraft(row pgx.Row) (AircraftInfo, error) {
	var a AircraftInfo
	var ts *time.Time
	var lat, lon *float64
	var onGround *bool
	var pr PositionRow
	err := row.Scan(&a.Icao24, &a.InRegistry, &a.Registration, &a.TypeCode, &a.OperatorICAO,
		&ts, &lat, &lon, &pr.AltFt, &pr.GsKt, &pr.TrackDeg, &onGround, &pr.Callsign, &pr.Phase)
	if err != nil {
		return a, err
	}
	if ts != nil && lat != nil && lon != nil {
		pr.Ts, pr.Lat, pr.Lon = *ts, *lat, *lon
		pr.OnGround = onGround != nil && *onGround
		a.Pos = &pr
	}
	return a, nil
}

// Aircraft returns the registry row and the latest position with ts in (since, until]. It
// returns ErrNotFound when the aircraft is blocked (by icao24 or registration) or when there
// is neither a registry row nor a position.
func (p *PG) Aircraft(ctx context.Context, icao24 string, since, until time.Time) (AircraftInfo, error) {
	a, err := scanAircraft(p.Pool.QueryRow(ctx, `
		SELECT $1::text, ac.icao24 IS NOT NULL, ac.registration, ac.type_code, ac.operator_icao, `+posCols+`
		FROM (SELECT 1) one
		LEFT JOIN aircraft ac ON ac.icao24 = $1
		LEFT JOIN LATERAL (SELECT * FROM aircraft_position x WHERE x.icao24 = $1 AND x.ts > $2 AND x.ts <= $3
		                   ORDER BY x.ts DESC LIMIT 1) p ON true
		WHERE NOT `+blockedSQL("$1", "ac.registration"), icao24, since, until))
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !a.InRegistry && a.Pos == nil) {
		return AircraftInfo{}, ErrNotFound
	}
	return a, err
}

// SearchFlights matches q (already normalised: trimmed, no spaces) against icao24 (exact),
// registration (exact, case-insensitive) and callsigns heard in (since, until] (prefix). Blocked
// aircraft are never returned. Best match first: icao24, exact callsign, registration, newest.
func (p *PG) SearchFlights(ctx context.Context, q string, since, until time.Time, limit int) ([]AircraftInfo, error) {
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.ToUpper(q))
	rows, err := p.Pool.Query(ctx, `
		WITH cand AS (
			SELECT icao24 FROM aircraft WHERE icao24 = lower($1) OR upper(registration) = upper($1)
			UNION
			SELECT DISTINCT icao24 FROM aircraft_position
			WHERE ts > $2 AND ts <= $3 AND (icao24 = lower($1) OR upper(callsign) LIKE $4 || '%' ESCAPE '\')
		)
		SELECT c.icao24, ac.icao24 IS NOT NULL, ac.registration, ac.type_code, ac.operator_icao, `+posCols+`
		FROM cand c
		LEFT JOIN aircraft ac ON ac.icao24 = c.icao24
		LEFT JOIN LATERAL (SELECT * FROM aircraft_position x WHERE x.icao24 = c.icao24 AND x.ts > $2 AND x.ts <= $3
		                   ORDER BY x.ts DESC LIMIT 1) p ON true
		WHERE NOT `+blockedSQL("c.icao24", "ac.registration")+`
		ORDER BY c.icao24 = lower($1) DESC, upper(p.callsign) = upper($1) DESC,
		         upper(ac.registration) = upper($1) DESC NULLS LAST, p.ts DESC NULLS LAST, c.icao24
		LIMIT $5`, q, since, until, esc, limit)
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

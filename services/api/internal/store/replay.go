package store

import (
	"context"
	"time"
)

// ---- replay positions (WP9)

// BBox is a map rectangle in degrees (no antimeridian crossing).
type BBox struct{ MinLon, MinLat, MaxLon, MaxLat float64 }

// Track is one aircraft's points in a replay window.
type Track struct {
	Icao24   string
	Callsign string // latest non-empty callsign in the window
	Points   []PositionRow
}

// Positions returns tracks in bbox with ts in [from, to), oldest point first, grouped by
// aircraft. Raw 1 Hz rows (aircraft_position, whole-second grid) are used from rawHorizon on;
// older minutes come from the 1-minute downsample (aircraft_position_1m). Blocked aircraft (by
// icao24 or registration) are excluded even if rows predate their block. At most maxPoints
// points are returned; truncated reports when the cap was hit.
func (p *PG) Positions(ctx context.Context, b BBox, from, to, rawHorizon time.Time, maxPoints int) (tracks []Track, truncated bool, err error) {
	rows, err := p.Pool.Query(ctx, `
		WITH pts AS (
			SELECT icao24, ts, lat, lon, alt_ft, gs_kt, track_deg, on_ground, callsign, phase
			FROM aircraft_position
			WHERE ts >= greatest($5::timestamptz, $7::timestamptz) AND ts < $6
			  AND lon BETWEEN $1 AND $3 AND lat BETWEEN $2 AND $4
			UNION ALL
			SELECT icao24, bucket, lat, lon, alt_ft, gs_kt::real, track_deg, on_ground, callsign, phase
			FROM aircraft_position_1m
			WHERE bucket >= $5 AND bucket < least($6::timestamptz, $7::timestamptz)
			  AND lon BETWEEN $1 AND $3 AND lat BETWEEN $2 AND $4
		)
		SELECT p.icao24, `+posCols+`
		FROM pts p
		LEFT JOIN aircraft ac ON ac.icao24 = p.icao24
		WHERE NOT `+blockedSQL("p.icao24", "ac.registration")+`
		ORDER BY p.icao24, p.ts
		LIMIT $8`, b.MinLon, b.MinLat, b.MaxLon, b.MaxLat, from, to, rawHorizon, maxPoints+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var icao string
		var r PositionRow
		if err := rows.Scan(&icao, &r.Ts, &r.Lat, &r.Lon, &r.AltFt, &r.GsKt, &r.TrackDeg, &r.OnGround, &r.Callsign, &r.Phase); err != nil {
			return nil, false, err
		}
		if n++; n > maxPoints {
			truncated = true
			break
		}
		if len(tracks) == 0 || tracks[len(tracks)-1].Icao24 != icao {
			tracks = append(tracks, Track{Icao24: icao})
		}
		t := &tracks[len(tracks)-1]
		if r.Callsign != nil && *r.Callsign != "" {
			t.Callsign = *r.Callsign
		}
		t.Points = append(t.Points, r)
	}
	return tracks, truncated, rows.Err()
}

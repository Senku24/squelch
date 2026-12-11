package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// ---- follow / AutoSwitch (WP11)

// FacilityRow is a facility with its AutoSwitch geometry and its airport.
type FacilityRow struct {
	ID, Kind, Ident, Name, Market string
	AirportICAO                   *string
	Geometry                      json.RawMessage
	AirportLat, AirportLon        *float64
	ElevationFt                   *int
}

// FollowFeedRow is a live feed AutoSwitch may tune to.
type FollowFeedRow struct {
	ID, FacilityID, Kind, Label string
	FrequencyKHz                int
}

// FollowData loads facilities and live feeds (pending and disabled feeds are never tuned).
func (p *PG) FollowData(ctx context.Context) ([]FacilityRow, []FollowFeedRow, error) {
	rows, err := p.Pool.Query(ctx, `
		SELECT fa.id::text, fa.kind::text, fa.ident, fa.name, fa.market::text, fa.airport_icao, coalesce(fa.geometry_geojson::text, ''),
		       a.lat, a.lon, a.elevation_ft
		FROM facility fa LEFT JOIN airport a ON a.icao = fa.airport_icao`)
	if err != nil {
		return nil, nil, err
	}
	var facs []FacilityRow
	for rows.Next() {
		var f FacilityRow
		var g string
		if err := rows.Scan(&f.ID, &f.Kind, &f.Ident, &f.Name, &f.Market, &f.AirportICAO, &g, &f.AirportLat, &f.AirportLon, &f.ElevationFt); err != nil {
			rows.Close()
			return nil, nil, err
		}
		if g != "" {
			f.Geometry = json.RawMessage(g)
		}
		facs = append(facs, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	rows, err = p.Pool.Query(ctx, `SELECT id::text, facility_id::text, kind::text, label, frequency_khz FROM feed WHERE legal_status = 'live'`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var feeds []FollowFeedRow
	for rows.Next() {
		var f FollowFeedRow
		if err := rows.Scan(&f.ID, &f.FacilityID, &f.Kind, &f.Label, &f.FrequencyKHz); err != nil {
			return nil, nil, err
		}
		feeds = append(feeds, f)
	}
	return facs, feeds, rows.Err()
}

// AircraftBlocked reports whether icao24 is on the block list (directly or by registration).
func (p *PG) AircraftBlocked(ctx context.Context, icao24 string) (bool, error) {
	var b bool
	err := p.Pool.QueryRow(ctx, `SELECT `+blockedSQL("$1", "(SELECT registration FROM aircraft WHERE icao24 = $1)"), icao24).Scan(&b)
	return b, err
}

// AircraftLog returns transmissions on live feeds whose latest attribution names icao24,
// starting in [from, to), oldest first. Callers check the block list first.
func (p *PG) AircraftLog(ctx context.Context, icao24 string, from, to time.Time, limit int) ([]Transmission, error) {
	rows, err := p.Pool.Query(ctx, `
		SELECT t.id, t.feed_id::text, t.start_ts, t.end_ts, t.audio_uri,
		       tr.transmission_id IS NOT NULL, coalesce(tr.text, ''), coalesce(tr.words, '[]'::jsonb), coalesce(tr.speaker_role::text, 'unknown'),
		       coalesce(tr.callsigns, '{}'), coalesce(tr.model_version, ''), at.icao24, at.score
		FROM transmission t
		JOIN feed f ON f.id = t.feed_id AND f.legal_status = 'live'
		JOIN LATERAL (SELECT * FROM attribution y WHERE y.transmission_id = t.id ORDER BY y.created_at DESC LIMIT 1) at ON at.icao24 = $1
		LEFT JOIN LATERAL (SELECT * FROM transcript x WHERE x.transmission_id = t.id ORDER BY x.model_rank DESC, x.created_at DESC LIMIT 1) tr ON true
		WHERE t.id IN (SELECT transmission_id FROM attribution WHERE icao24 = $1 AND created_at >= $2::timestamptz - interval '1 day')
		  AND t.start_ts >= $2 AND t.start_ts < $3
		ORDER BY t.start_ts
		LIMIT $4`, icao24, from, to, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Transmission
	for rows.Next() {
		var t Transmission
		var words []byte
		var icao *string
		var score float32
		if err := rows.Scan(&t.ID, &t.FeedID, &t.StartTs, &t.EndTs, &t.AudioURI, &t.HasTranscript, &t.Text, &words, &t.SpeakerRole,
			&t.Callsigns, &t.ModelVersion, &icao, &score); err != nil {
			return nil, err
		}
		if t.HasTranscript {
			_ = json.Unmarshal(words, &t.Words)
		}
		t.HasAttribution, t.Icao24, t.Score = true, icao, score
		out = append(out, t)
	}
	return out, rows.Err()
}

// FeedInfo is what the WebSocket fan-out needs about a subscribed feed.
type FeedInfo struct {
	AirportICAO  string
	Label        string
	State        string // live | degraded | offline
	LastPacketAt *time.Time
}

// FeedInfo loads a feed's airport, label and current state.
func (p *PG) FeedInfo(ctx context.Context, feedID string) (FeedInfo, error) {
	var fi FeedInfo
	var icao *string
	err := p.Pool.QueryRow(ctx, `
		SELECT fa.airport_icao, f.label, coalesce(fs.state, 'offline'), fs.last_packet_at
		FROM feed f JOIN facility fa ON fa.id = f.facility_id LEFT JOIN feed_status fs ON fs.feed_id = f.id
		WHERE f.id = $1`, feedID).Scan(&icao, &fi.Label, &fi.State, &fi.LastPacketAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return fi, ErrNotFound
	}
	if icao != nil {
		fi.AirportICAO = *icao
	}
	return fi, err
}

// LiveFeedIDs returns the subset of ids whose feed is still legal_status = 'live'.
func (p *PG) LiveFeedIDs(ctx context.Context, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := p.Pool.Query(ctx, `SELECT id::text FROM feed WHERE id = ANY($1::uuid[]) AND legal_status = 'live'`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// ---- public share views (apps/web-share)

// ErrGone means the shared object existed but expired or was removed.
var ErrGone = errors.New("store: gone")

// ShareFeedRow is the feed and airport of a shared clip or event.
type ShareFeedRow struct {
	Label        string
	Kind         string
	FrequencyKHz int
	AirportICAO  *string
	AirportIATA  *string
	AirportName  *string
	AirportCity  *string
	Market       *string
	FacilityName string
}

// ShareLine is one transmission of a share excerpt. Callsign is set only when the latest
// attribution is confident and not blocked (the block-list trigger nulls icao24), so a blocked or
// unsure pilot transmission never carries a label.
type ShareLine struct {
	Start    time.Time
	End      *time.Time
	Role     string
	Text     string
	Callsign *string
}

// ShareClipRow is a clip as the public share page sees it.
type ShareClipRow struct {
	Slug      string
	Status    string
	From, To  time.Time
	ExpiresAt time.Time
	AudioURI  *string
	VideoURI  *string
	FeedID    string
	Feed      ShareFeedRow
}

// ShareEventRow is a published event as the public share page sees it.
type ShareEventRow struct {
	ID, Type, Severity string
	Title              string
	Summary, Quote     *string
	DetectedAt         time.Time
	PublishedAt        *time.Time
	ViewCount          int64
	ReplayFrom         *time.Time
	Feed               *ShareFeedRow
	AirportICAO        *string
}

const shareFeedCols = `f.label, f.kind::text, f.frequency_khz, a.icao, a.iata, a.name, a.city, a.market::text, fac.name`

func scanShareFeed(dst *ShareFeedRow) []any {
	return []any{&dst.Label, &dst.Kind, &dst.FrequencyKHz, &dst.AirportICAO, &dst.AirportIATA, &dst.AirportName, &dst.AirportCity, &dst.Market, &dst.FacilityName}
}

// ShareClip loads a clip by slug. Expired clips return ErrGone; unknown slugs ErrNotFound.
func (p *PG) ShareClip(ctx context.Context, slug string) (ShareClipRow, error) {
	var c ShareClipRow
	dst := append([]any{&c.Slug, &c.Status, &c.From, &c.To, &c.ExpiresAt, &c.AudioURI, &c.VideoURI, &c.FeedID}, scanShareFeed(&c.Feed)...)
	err := p.Pool.QueryRow(ctx, `SELECT c.share_slug, c.status, c.from_ts, c.to_ts, c.expires_at, c.audio_uri, c.video_uri, c.feed_id::text, `+shareFeedCols+`
		FROM clip c JOIN feed f ON f.id = c.feed_id JOIN facility fac ON fac.id = f.facility_id
		LEFT JOIN airport a ON a.icao = fac.airport_icao
		WHERE c.share_slug = $1`, slug).Scan(dst...)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, ErrNotFound
	}
	if err != nil {
		return c, err
	}
	if !c.ExpiresAt.After(time.Now()) || c.Status == "failed" {
		return c, ErrGone
	}
	return c, nil
}

// ShareLines returns the transmissions of a feed overlapping [from, to), newest transcript per
// transmission, at most limit lines.
func (p *PG) ShareLines(ctx context.Context, feedID string, from, to time.Time, limit int) ([]ShareLine, error) {
	return p.shareLines(ctx, `t.feed_id = $1 AND t.start_ts < $3 AND coalesce(t.end_ts, t.start_ts) >= $2`, limit, feedID, from, to)
}

// ShareEvent loads a published event (anything else is ErrNotFound).
func (p *PG) ShareEvent(ctx context.Context, id string) (ShareEventRow, error) {
	var e ShareEventRow
	var fr ShareFeedRow
	var label *string
	var kind *string
	var freq *int
	var facName *string
	err := p.Pool.QueryRow(ctx, `SELECT e.id::text, e.type, e.severity::text, e.title, e.summary, e.quote, e.detected_at, e.published_at,
			e.view_count, e.replay_from, coalesce(e.airport_icao, fac.airport_icao),
			f.label, f.kind::text, f.frequency_khz, a.icao, a.iata, a.name, a.city, a.market::text, fac.name
		FROM event e
		LEFT JOIN feed f ON f.id = e.feed_id
		LEFT JOIN facility fac ON fac.id = f.facility_id
		LEFT JOIN airport a ON a.icao = coalesce(e.airport_icao, fac.airport_icao)
		WHERE e.id = $1 AND e.status = 'published' AND e.title IS NOT NULL`, id).Scan(
		&e.ID, &e.Type, &e.Severity, &e.Title, &e.Summary, &e.Quote, &e.DetectedAt, &e.PublishedAt,
		&e.ViewCount, &e.ReplayFrom, &e.AirportICAO,
		&label, &kind, &freq, &fr.AirportICAO, &fr.AirportIATA, &fr.AirportName, &fr.AirportCity, &fr.Market, &facName)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, ErrNotFound
	}
	if err != nil {
		return e, err
	}
	if label != nil {
		fr.Label = *label
		if kind != nil {
			fr.Kind = *kind
		}
		if freq != nil {
			fr.FrequencyKHz = *freq
		}
		if facName != nil {
			fr.FacilityName = *facName
		}
		e.Feed = &fr
	} else if fr.AirportICAO != nil {
		e.Feed = &fr // airport only; Label empty
	}
	return e, nil
}

// ShareEventLines returns the event's evidence transmissions, oldest first.
func (p *PG) ShareEventLines(ctx context.Context, eventID string, limit int) ([]ShareLine, error) {
	return p.shareLines(ctx, `t.id IN (SELECT transmission_id FROM event_transmission WHERE event_id = $1)`, limit, eventID)
}

func (p *PG) shareLines(ctx context.Context, where string, limit int, args ...any) ([]ShareLine, error) {
	args = append(args, limit)
	rows, err := p.Pool.Query(ctx, `SELECT t.start_ts, t.end_ts, tr.speaker_role::text, tr.text,
			CASE WHEN at.icao24 IS NOT NULL AND cardinality(tr.callsigns) > 0 THEN tr.callsigns[1] END
		FROM transmission t
		JOIN LATERAL (SELECT text, speaker_role, callsigns FROM transcript x WHERE x.transmission_id = t.id
			ORDER BY model_rank DESC, created_at DESC LIMIT 1) tr ON true
		LEFT JOIN LATERAL (SELECT icao24, method FROM attribution y WHERE y.transmission_id = t.id
			ORDER BY created_at DESC LIMIT 1) at ON true
		WHERE `+where+`
		  AND coalesce(at.method, '') NOT LIKE '%+blocked%'
		  AND NOT EXISTS (SELECT 1 FROM blocked_aircraft b
			WHERE b.icao24 = at.icao24 OR (b.registration IS NOT NULL AND b.registration = ANY (tr.callsigns)))
		ORDER BY t.start_ts LIMIT $`+itoa(len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShareLine
	for rows.Next() {
		var l ShareLine
		if err := rows.Scan(&l.Start, &l.End, &l.Role, &l.Text, &l.Callsign); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

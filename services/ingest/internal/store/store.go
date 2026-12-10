// Package store is ingest's Postgres access: receivers, feeds, transmissions, feed status and
// the aircraft block list.
package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/squelch/squelch/packages/edgekit/backfill"
)

// ErrNotFound is returned for unknown receivers.
var ErrNotFound = errors.New("store: not found")

// Receiver is a receiver row.
type Receiver struct {
	ID       string
	SiteName string
	Status   string // provisioned | active | revoked
}

// Feed is a feed row (the fields ingest needs).
type Feed struct {
	ID          string
	LegalStatus string // live | pending_legal | disabled
}

// Transmission is a closed transmission. Times are cloud time: receiver time minus ClockOffsetMs.
type Transmission struct {
	ID            string
	FeedID        string
	StartMs       int64
	EndMs         int64
	ClockOffsetMs int64
	Frames        int
	AudioURI      string
	TraceID       string
	Source        string // live | backfill
}

// FeedStatus is a feed_status row.
type FeedStatus struct {
	FeedID       string
	State        string // live | degraded | offline
	LastPacketAt time.Time
	SquelchDuty  *float64
	SNRDB        *float64
}

// Store is what ingest needs from Postgres.
type Store interface {
	ReceiverByFingerprint(ctx context.Context, fingerprint string) (Receiver, error)
	Feeds(ctx context.Context, receiverID string) ([]Feed, error)
	// Coverage returns the receiver-time spans of stored transmissions overlapping [fromMs, toMs).
	Coverage(ctx context.Context, feedID string, fromMs, toMs int64) ([]backfill.Range, error)
	// InsertTransmission inserts a closed transmission; false if the id already exists.
	InsertTransmission(ctx context.Context, t Transmission) (bool, error)
	UpsertFeedStatus(ctx context.Context, s FeedStatus) error
	TouchReceiver(ctx context.Context, receiverID string, at time.Time) error
	BlockedICAO(ctx context.Context) (map[string]bool, error)
	Ping(ctx context.Context) error
}

// PG implements Store on a pgx pool.
type PG struct{ pool *pgxpool.Pool }

// Open connects to Postgres.
func Open(ctx context.Context, url string) (*PG, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = 16
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &PG{pool: pool}, nil
}

// Close closes the pool.
func (p *PG) Close() { p.pool.Close() }

// Ping checks the connection.
func (p *PG) Ping(ctx context.Context) error { return p.pool.Ping(ctx) }

func (p *PG) ReceiverByFingerprint(ctx context.Context, fp string) (Receiver, error) {
	var r Receiver
	err := p.pool.QueryRow(ctx, `SELECT id::text, site_name, status::text FROM receiver WHERE cert_fingerprint = $1`, fp).
		Scan(&r.ID, &r.SiteName, &r.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

func (p *PG) Feeds(ctx context.Context, receiverID string) ([]Feed, error) {
	rows, err := p.pool.Query(ctx, `SELECT id::text, legal_status::text FROM feed WHERE receiver_id = $1`, receiverID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Feed, error) {
		var f Feed
		return f, r.Scan(&f.ID, &f.LegalStatus)
	})
}

func (p *PG) Coverage(ctx context.Context, feedID string, fromMs, toMs int64) ([]backfill.Range, error) {
	// start_ts is indexed; receiver clock offsets are far below the hour of slack on each side.
	rows, err := p.pool.Query(ctx, `
		SELECT floor(extract(epoch FROM start_ts) * 1000)::bigint + clock_offset_ms,
		       floor(extract(epoch FROM end_ts) * 1000)::bigint + clock_offset_ms
		FROM transmission
		WHERE feed_id = $1 AND end_ts IS NOT NULL
		  AND start_ts < to_timestamp($3 / 1000.0) + interval '1 hour'
		  AND start_ts > to_timestamp($2 / 1000.0) - interval '1 hour 2 minutes'`, feedID, fromMs, toMs)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (backfill.Range, error) {
		var rg backfill.Range
		return rg, r.Scan(&rg.From, &rg.To)
	})
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, rg := range all {
		if rg.From < toMs && rg.To > fromMs {
			out = append(out, rg)
		}
	}
	return out, nil
}

func (p *PG) InsertTransmission(ctx context.Context, t Transmission) (bool, error) {
	tag, err := p.pool.Exec(ctx, `
		INSERT INTO transmission (id, feed_id, start_ts, end_ts, audio_uri, trace_id, source, clock_offset_ms, frames)
		VALUES ($1, $2, $3, $4, $5, $6, $7::tx_source, $8, $9)
		ON CONFLICT (id) DO NOTHING`,
		t.ID, t.FeedID, time.UnixMilli(t.StartMs).UTC(), time.UnixMilli(t.EndMs).UTC(), t.AudioURI, t.TraceID, t.Source, t.ClockOffsetMs, t.Frames)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (p *PG) UpsertFeedStatus(ctx context.Context, s FeedStatus) error {
	var last *time.Time
	if !s.LastPacketAt.IsZero() {
		t := s.LastPacketAt.UTC()
		last = &t
	}
	_, err := p.pool.Exec(ctx, `
		INSERT INTO feed_status (feed_id, state, last_packet_at, squelch_duty, snr_db, updated_at)
		VALUES ($1, $2, $3, $4, $5, now())
		ON CONFLICT (feed_id) DO UPDATE SET
		  state = EXCLUDED.state,
		  last_packet_at = coalesce(EXCLUDED.last_packet_at, feed_status.last_packet_at),
		  squelch_duty = coalesce(EXCLUDED.squelch_duty, feed_status.squelch_duty),
		  snr_db = coalesce(EXCLUDED.snr_db, feed_status.snr_db),
		  updated_at = now()`, s.FeedID, s.State, last, s.SquelchDuty, s.SNRDB)
	return err
}

func (p *PG) TouchReceiver(ctx context.Context, id string, at time.Time) error {
	_, err := p.pool.Exec(ctx, `UPDATE receiver SET last_seen_at = $2 WHERE id = $1`, id, at.UTC())
	return err
}

func (p *PG) BlockedICAO(ctx context.Context) (map[string]bool, error) {
	rows, err := p.pool.Query(ctx, `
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

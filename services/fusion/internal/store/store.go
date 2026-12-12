// Package store is fusion's Postgres access: aircraft_position writes, the block list, the
// aircraft registry, airports and the adsb.lol poller's leader lock.
package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/squelch/squelch/services/fusion/internal/track"
)

// Advisory lock keys (0x5371_0007_xxxx: WP7).
const (
	LockADSBLolPoller int64 = 0x537100070001
	LockLADDImport    int64 = 0x537100070002
)

// PG is the Postgres store.
type PG struct{ Pool *pgxpool.Pool }

// Open connects.
func Open(ctx context.Context, url string) (*PG, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = 8
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &PG{Pool: pool}, nil
}

func (p *PG) Close()                         { p.Pool.Close() }
func (p *PG) Ping(ctx context.Context) error { return p.Pool.Ping(ctx) }

// InsertPositions writes fused rows; rows already present (replays) are skipped. It returns the
// number inserted.
func (p *PG) InsertPositions(ctx context.Context, rows []track.Fused) (int64, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	n := len(rows)
	icao, src, phase := make([]string, n), make([]string, n), make([]string, n)
	ts := make([]time.Time, n)
	lat, lon := make([]float64, n), make([]float64, n)
	alt, vr := make([]*int32, n), make([]*int32, n)
	gs, trk := make([]*float32, n), make([]*float32, n)
	sq, cs := make([]*string, n), make([]*string, n)
	gnd := make([]bool, n)
	for i, r := range rows {
		icao[i], ts[i], lat[i], lon[i], gnd[i], phase[i], src[i] = r.Icao24, r.Ts, r.Lat, r.Lon, r.OnGround, r.Phase, r.Source
		alt[i], vr[i], gs[i], trk[i] = i32(r.AltFt), i32(r.VrateFpm), f32(r.GsKt), f32(r.TrackDeg)
		sq[i], cs[i] = r.Squawk, r.Callsign
	}
	tag, err := p.Pool.Exec(ctx, `
		INSERT INTO aircraft_position (icao24, ts, lat, lon, alt_ft, gs_kt, track_deg, vrate_fpm, squawk, callsign, on_ground, phase, source)
		SELECT * FROM unnest($1::text[], $2::timestamptz[], $3::float8[], $4::float8[], $5::int[], $6::real[], $7::real[],
		                     $8::int[], $9::text[], $10::text[], $11::bool[], $12::text[], $13::text[])
		ON CONFLICT (icao24, ts) DO NOTHING`,
		icao, ts, lat, lon, alt, gs, trk, vr, sq, cs, gnd, phase, src)
	return tag.RowsAffected(), err
}

func i32(v *int) *int32 {
	if v == nil {
		return nil
	}
	x := int32(*v)
	return &x
}

func f32(v *float64) *float32 {
	if v == nil {
		return nil
	}
	x := float32(*v)
	return &x
}

// BlockList returns blocked icao24 addresses (direct, or through the registry by registration)
// and blocked registrations (for sources that report a tail number, i.e. adsb.lol).
func (p *PG) BlockList(ctx context.Context) (icao, reg map[string]bool, err error) {
	icao, reg = map[string]bool{}, map[string]bool{}
	rows, err := p.Pool.Query(ctx, `
		SELECT lower(icao24), NULL FROM blocked_aircraft WHERE icao24 IS NOT NULL
		UNION
		SELECT lower(a.icao24), NULL FROM aircraft a JOIN blocked_aircraft b ON upper(b.registration) = upper(a.registration)
		UNION
		SELECT NULL, upper(registration) FROM blocked_aircraft WHERE registration IS NOT NULL`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var i, r *string
		if err := rows.Scan(&i, &r); err != nil {
			return nil, nil, err
		}
		if i != nil {
			icao[*i] = true
		}
		if r != nil {
			reg[*r] = true
		}
	}
	return icao, reg, rows.Err()
}

// PurgePositions deletes stored positions of aircraft that became blocked (an owner request or
// a new LADD entry must also remove history, not only future fixes).
func (p *PG) PurgePositions(ctx context.Context, icao []string) (int64, error) {
	var total int64
	for len(icao) > 0 {
		batch := icao[:min(500, len(icao))]
		icao = icao[len(batch):]
		tag, err := p.Pool.Exec(ctx, `DELETE FROM aircraft_position WHERE icao24 = ANY($1)`, batch)
		if err != nil {
			return total, err
		}
		total += tag.RowsAffected()
	}
	return total, nil
}

// Airports returns reference points for phase of flight.
func (p *PG) Airports(ctx context.Context) ([]track.Airport, error) {
	rows, err := p.Pool.Query(ctx, `SELECT icao, lat, lon, coalesce(elevation_ft, 0) FROM airport`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (track.Airport, error) {
		var a track.Airport
		err := r.Scan(&a.ICAO, &a.Lat, &a.Lon, &a.ElevationFt)
		return a, err
	})
}

// AircraftInfo is a registry row.
type AircraftInfo struct {
	Registration, TypeCode, Category *string
}

// Aircraft returns the registry row (ok=false if none).
func (p *PG) Aircraft(ctx context.Context, icao string) (AircraftInfo, bool, error) {
	var a AircraftInfo
	err := p.Pool.QueryRow(ctx, `SELECT registration, type_code, category FROM aircraft WHERE icao24 = $1`, icao).
		Scan(&a.Registration, &a.TypeCode, &a.Category)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, false, nil
	}
	return a, err == nil, err
}

// CompleteAircraft inserts a registry row or fills its missing fields from adsb.lol metadata.
// Existing values are never overwritten (the registry import is authoritative). It reports
// whether a row changed.
func (p *PG) CompleteAircraft(ctx context.Context, icao string, a AircraftInfo) (bool, error) {
	tag, err := p.Pool.Exec(ctx, `
		INSERT INTO aircraft (icao24, registration, type_code, category) VALUES ($1, $2, $3, $4)
		ON CONFLICT (icao24) DO UPDATE SET
		  registration = coalesce(aircraft.registration, EXCLUDED.registration),
		  type_code    = coalesce(aircraft.type_code, EXCLUDED.type_code),
		  category     = coalesce(aircraft.category, EXCLUDED.category)
		WHERE (aircraft.registration IS NULL AND EXCLUDED.registration IS NOT NULL)
		   OR (aircraft.type_code IS NULL AND EXCLUDED.type_code IS NOT NULL)
		   OR (aircraft.category IS NULL AND EXCLUDED.category IS NOT NULL)`,
		icao, a.Registration, a.TypeCode, a.Category)
	return tag.RowsAffected() > 0, err
}

// LADDEntry is one line of the FAA LADD list.
type LADDEntry struct {
	Icao24       string // lower-case hex, or empty
	Registration string // upper-case tail number, or empty
}

// ErrShrink refuses an import that would unblock many aircraft at once (likely a truncated or
// wrong file); unblocking must never happen by accident.
var ErrShrink = errors.New("ladd import refused: new list is much smaller than the current one")

// ImportLADD replaces the LADD-sourced block-list rows with entries. Owner and privacy requests
// are untouched. The import is refused when it would remove more than (1-minKeep) of the
// current LADD rows.
func (p *PG) ImportLADD(ctx context.Context, entries []LADDEntry, minKeep float64) (added, removed int64, err error) {
	if len(entries) == 0 {
		return 0, 0, ErrShrink
	}
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, LockLADDImport); err != nil {
		return 0, 0, err
	}
	var current int64
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM blocked_aircraft WHERE source = 'ladd'`).Scan(&current); err != nil {
		return 0, 0, err
	}
	if float64(len(entries)) < float64(current)*minKeep {
		return 0, 0, fmt.Errorf("%w (%d entries, %d current)", ErrShrink, len(entries), current)
	}
	icao, reg := make([]*string, len(entries)), make([]*string, len(entries))
	icaoKeys, regKeys := []string{}, []string{} // never nil: = ANY(NULL) would match nothing and keep stale rows
	for i, e := range entries {
		if e.Icao24 != "" {
			icao[i] = &entries[i].Icao24
			icaoKeys = append(icaoKeys, e.Icao24)
		}
		if e.Registration != "" {
			reg[i] = &entries[i].Registration
			regKeys = append(regKeys, e.Registration)
		}
	}
	tag, err := tx.Exec(ctx, `
		INSERT INTO blocked_aircraft (id, icao24, registration, source)
		SELECT gen_random_uuid(), i, r, 'ladd' FROM unnest($1::text[], $2::text[]) AS t(i, r)
		WHERE i IS NOT NULL OR r IS NOT NULL
		ON CONFLICT DO NOTHING`, icao, reg)
	if err != nil {
		return 0, 0, err
	}
	added = tag.RowsAffected()
	tag, err = tx.Exec(ctx, `
		DELETE FROM blocked_aircraft WHERE source = 'ladd'
		  AND NOT (coalesce(lower(icao24), '') = ANY($1) OR coalesce(upper(registration), '') = ANY($2))`,
		icaoKeys, regKeys)
	if err != nil {
		return 0, 0, err
	}
	removed = tag.RowsAffected()
	return added, removed, tx.Commit(ctx)
}

// TryLock takes a session advisory lock on a dedicated connection. The lock lives until release
// is called or the connection dies; lost is closed when a health check finds the connection gone.
func (p *PG) TryLock(ctx context.Context, key int64) (release func(), lost <-chan struct{}, ok bool, err error) {
	conn, err := p.Pool.Acquire(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&ok); err != nil || !ok {
		conn.Release()
		return nil, nil, false, err
	}
	done, lostc, exited := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(exited)
		t := time.NewTicker(10 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				err := conn.Ping(c)
				cancel()
				if err != nil {
					close(lostc)
					return
				}
			}
		}
	}()
	var once sync.Once
	release = func() {
		once.Do(func() {
			close(done)
			<-exited // the connection is not safe for concurrent use: wait for the health check
			c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = conn.Exec(c, `SELECT pg_advisory_unlock($1)`, key)
			conn.Release()
		})
	}
	return release, lostc, true, nil
}

// NormalizeRegistration upper-cases and trims a tail number.
func NormalizeRegistration(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

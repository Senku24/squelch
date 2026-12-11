// Package retention is the daily retention cron (WP9, docs/BACKEND.md component j,
// docs/MARKETS_AND_LEGAL.md rule 7): transmission audio past 30 days, expired clips, orphan
// objects (no row, older than 24 h) and a check that the TimescaleDB position policies (30
// days raw, then the 1-minute downsample aircraft_position_1m) are installed. One replica runs
// it at a time (Postgres advisory lock), at most once per interval across replicas. It runs
// inside the API (RETENTION_ENABLED) or once via cmd/retention.
package retention

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/squelch/squelch/services/api/internal/objstore"
)

var (
	deleted = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "retention_deleted_total",
		Help: "Rows or objects removed by retention, by kind: audio, clip, orphan_audio, orphan_clip."}, []string{"kind"})
	runSeconds = prometheus.NewHistogram(prometheus.HistogramOpts{Name: "retention_run_seconds",
		Help: "Retention run duration.", Buckets: []float64{1, 5, 15, 60, 300, 900, 3600}})
	errorsTotal = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "retention_errors_total",
		Help: "Retention step failures by kind."}, []string{"kind"})
	lastSuccess = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "retention_last_success_timestamp_seconds",
		Help: "Unix time of the last successful retention step by kind (alert when older than 2 days)."}, []string{"kind"})
	policies = prometheus.NewGauge(prometheus.GaugeOpts{Name: "retention_position_policies",
		Help: "TimescaleDB position retention/downsample jobs installed (expected 3)."})
)

// Metrics are the cron's collectors.
func Metrics() []prometheus.Collector {
	return []prometheus.Collector{deleted, runSeconds, errorsTotal, lastSuccess, policies}
}

// Config tunes retention.
type Config struct {
	Every          time.Duration // run interval (default 24 h)
	AudioRetention time.Duration // transmission audio kept (default 30 days)
	OrphanMinAge   time.Duration // objects younger than this are never orphans (default 24 h: upload precedes the row)
	OrphanDays     int           // days of audio prefixes swept per run (default 3)
	FullOrphanScan bool          // sweep every audio/ object (cmd/retention -full)
	Batch          int
}

func (c *Config) defaults() {
	if c.Every <= 0 {
		c.Every = 24 * time.Hour
	}
	if c.AudioRetention <= 0 {
		c.AudioRetention = 30 * 24 * time.Hour
	}
	if c.OrphanMinAge <= 0 {
		c.OrphanMinAge = 24 * time.Hour
	}
	if c.OrphanDays <= 0 {
		c.OrphanDays = 3
	}
	if c.Batch <= 0 {
		c.Batch = 1000
	}
}

// Cron is the retention job.
type Cron struct {
	pool *pgxpool.Pool
	obj  *objstore.Store
	cfg  Config
	log  *slog.Logger
	now  func() time.Time
}

// New returns the job.
func New(pool *pgxpool.Pool, obj *objstore.Store, cfg Config, log *slog.Logger) *Cron {
	cfg.defaults()
	return &Cron{pool: pool, obj: obj, cfg: cfg, log: log.With("component", "retention"), now: time.Now}
}

// Report counts what one run removed.
type Report struct {
	Audio, Clips, OrphanAudio, OrphanClips int
	Policies                               int
}

const lockKey = "squelch.retention"

// Run checks every 10 minutes whether a run is due and runs it under the advisory lock.
func (c *Cron) Run(ctx context.Context) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		if _, ran, err := c.RunIfDue(ctx, false); err != nil && ctx.Err() == nil {
			c.log.Error("retention run failed", "err", err)
		} else if ran {
			c.log.Info("retention run finished")
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// RunIfDue runs retention when no replica has completed a run within the interval (force
// ignores the interval). ran is false when it was not due or another replica holds the lock.
func (c *Cron) RunIfDue(ctx context.Context, force bool) (Report, bool, error) {
	conn, err := c.pool.Acquire(ctx)
	if err != nil {
		return Report{}, false, err
	}
	defer conn.Release()
	var got bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtext($1))`, lockKey).Scan(&got); err != nil || !got {
		return Report{}, false, err
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, lockKey)
	}()
	if !force {
		var last time.Time
		err := conn.QueryRow(ctx, `SELECT watermark_ts FROM retention_state WHERE kind = 'run'`).Scan(&last)
		if err == nil && c.now().Sub(last) < c.cfg.Every-time.Minute {
			return Report{}, false, nil
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return Report{}, false, err
		}
	}
	rep, err := c.RunOnce(ctx)
	if err == nil {
		_, err = c.pool.Exec(ctx, `INSERT INTO retention_state (kind, watermark_ts) VALUES ('run', $1)
			ON CONFLICT (kind) DO UPDATE SET watermark_ts = EXCLUDED.watermark_ts, updated_at = now()`, c.now())
	}
	return rep, true, err
}

// RunOnce runs every step; a failing step does not stop the others.
func (c *Cron) RunOnce(ctx context.Context) (Report, error) {
	start := time.Now()
	defer func() { runSeconds.Observe(time.Since(start).Seconds()) }()
	var rep Report
	var errs []error
	step := func(kind string, fn func() (int, error), into *int) {
		n, err := fn()
		*into += n
		if err != nil {
			errorsTotal.WithLabelValues(kind).Inc()
			errs = append(errs, fmt.Errorf("%s: %w", kind, err))
			c.log.Error("retention step failed", "kind", kind, "removed", n, "err", err)
			return
		}
		lastSuccess.WithLabelValues(kind).SetToCurrentTime()
		c.log.Info("retention step", "kind", kind, "count", n)
	}
	step("audio", func() (int, error) { return c.Audio(ctx) }, &rep.Audio)
	step("clip", func() (int, error) { return c.Clips(ctx) }, &rep.Clips)
	step("positions", func() (int, error) { return c.Policies(ctx) }, &rep.Policies)
	step("orphan_audio", func() (int, error) { return c.OrphanAudio(ctx) }, &rep.OrphanAudio)
	step("orphan_clip", func() (int, error) { return c.OrphanClips(ctx) }, &rep.OrphanClips)
	return rep, errors.Join(errs...)
}

// Audio deletes the objects of transmissions that started before the retention horizon,
// walking (start_ts, id) from the stored watermark. Rows stay (closed transmissions are
// immutable; transcripts and events keep referencing them); the API never serves audio past
// the horizon (replay windows end at 30 days). The watermark advances only past batches whose
// objects were all deleted.
func (c *Cron) Audio(ctx context.Context) (int, error) {
	var wmTs time.Time
	var wmID string
	err := c.pool.QueryRow(ctx, `SELECT watermark_ts, watermark_id FROM retention_state WHERE kind = 'audio'`).Scan(&wmTs, &wmID)
	if errors.Is(err, pgx.ErrNoRows) {
		wmTs, wmID = time.Unix(0, 0).UTC(), ""
	} else if err != nil {
		return 0, err
	}
	horizon := c.now().Add(-c.cfg.AudioRetention)
	total := 0
	for {
		rows, err := c.pool.Query(ctx, `SELECT id, start_ts, audio_uri FROM transmission
			WHERE (start_ts, id) > ($1, $2) AND start_ts < $3 ORDER BY start_ts, id LIMIT $4`, wmTs, wmID, horizon, c.cfg.Batch)
		if err != nil {
			return total, err
		}
		var keys []string
		var lastTs time.Time
		var lastID string
		n := 0
		for rows.Next() {
			var id string
			var ts time.Time
			var uri *string
			if err := rows.Scan(&id, &ts, &uri); err != nil {
				rows.Close()
				return total, err
			}
			n++
			lastTs, lastID = ts, id
			if uri != nil && c.obj != nil {
				if k, err := c.obj.Key(*uri); err == nil {
					keys = append(keys, k)
				}
			}
		}
		if err := rows.Err(); err != nil {
			return total, err
		}
		if n == 0 {
			return total, nil
		}
		if c.obj != nil {
			removed, err := c.obj.Remove(ctx, keys)
			deleted.WithLabelValues("audio").Add(float64(removed))
			total += removed
			if err != nil {
				return total, err // watermark not advanced: retried next run
			}
		}
		if _, err := c.pool.Exec(ctx, `INSERT INTO retention_state (kind, watermark_ts, watermark_id) VALUES ('audio', $1, $2)
			ON CONFLICT (kind) DO UPDATE SET watermark_ts = EXCLUDED.watermark_ts, watermark_id = EXCLUDED.watermark_id, updated_at = now()`,
			lastTs, lastID); err != nil {
			return total, err
		}
		wmTs, wmID = lastTs, lastID
		if n < c.cfg.Batch {
			return total, nil
		}
	}
}

// Clips deletes expired clips: objects first, then rows.
func (c *Cron) Clips(ctx context.Context) (int, error) {
	total := 0
	for {
		rows, err := c.pool.Query(ctx, `SELECT id::text, audio_uri, video_uri FROM clip WHERE expires_at <= $1 ORDER BY expires_at LIMIT $2`,
			c.now(), c.cfg.Batch)
		if err != nil {
			return total, err
		}
		var ids, keys []string
		for rows.Next() {
			var id string
			var a, v *string
			if err := rows.Scan(&id, &a, &v); err != nil {
				rows.Close()
				return total, err
			}
			ids = append(ids, id)
			for _, u := range []*string{a, v} {
				if u != nil && c.obj != nil {
					if k, err := c.obj.Key(*u); err == nil {
						keys = append(keys, k)
					}
				}
			}
		}
		if err := rows.Err(); err != nil {
			return total, err
		}
		if len(ids) == 0 {
			return total, nil
		}
		if c.obj != nil {
			if _, err := c.obj.Remove(ctx, keys); err != nil {
				return total, err
			}
		}
		tag, err := c.pool.Exec(ctx, `DELETE FROM clip WHERE id = ANY($1::uuid[])`, ids)
		if err != nil {
			return total, err
		}
		deleted.WithLabelValues("clip").Add(float64(tag.RowsAffected()))
		total += int(tag.RowsAffected())
		if len(ids) < c.cfg.Batch {
			return total, nil
		}
	}
}

// Policies checks the TimescaleDB jobs that keep raw positions 30 days and downsample them
// (installed by migrations 0001 and 0005); it returns how many are present and errors when any
// is missing.
func (c *Cron) Policies(ctx context.Context) (int, error) {
	var n int
	err := c.pool.QueryRow(ctx, `
		SELECT count(*) FROM timescaledb_information.jobs j
		WHERE (j.proc_name = 'policy_retention' AND j.hypertable_name = 'aircraft_position')
		   OR (j.proc_name IN ('policy_retention', 'policy_refresh_continuous_aggregate')
		       AND j.hypertable_name IN (SELECT materialization_hypertable_name FROM timescaledb_information.continuous_aggregates
		                                 WHERE view_name = 'aircraft_position_1m'))`).Scan(&n)
	if err != nil {
		return 0, err
	}
	policies.Set(float64(n))
	if n < 3 {
		return n, fmt.Errorf("only %d of 3 position retention/downsample jobs installed", n)
	}
	return n, nil // TimescaleDB drops and downsamples chunks itself
}

// OrphanAudio deletes transmission audio objects that no transmission row references and that
// are older than OrphanMinAge (ingest uploads first, then writes the row). It sweeps the last
// OrphanDays day prefixes of every feed (audio/{feed}/{yyyy}/{mm}/{dd}/{id}.ogg), or every
// audio/ object with FullOrphanScan.
func (c *Cron) OrphanAudio(ctx context.Context) (int, error) {
	if c.obj == nil {
		return 0, nil
	}
	var prefixes []string
	if c.cfg.FullOrphanScan {
		prefixes = []string{"audio/"}
	} else {
		rows, err := c.pool.Query(ctx, `SELECT id::text FROM feed`)
		if err != nil {
			return 0, err
		}
		feeds, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return 0, err
		}
		today := c.now().UTC()
		for _, f := range feeds {
			for d := 0; d <= c.cfg.OrphanDays; d++ {
				prefixes = append(prefixes, "audio/"+f+"/"+today.AddDate(0, 0, -d).Format("2006/01/02")+"/")
			}
		}
	}
	cutoff := c.now().Add(-c.cfg.OrphanMinAge)
	total := 0
	for _, pre := range prefixes {
		var batch []objstore.Object
		flush := func() error {
			n, err := c.removeUnreferencedAudio(ctx, batch)
			total += n
			batch = batch[:0]
			return err
		}
		err := c.obj.List(ctx, pre, func(o objstore.Object) error {
			if o.LastModified.After(cutoff) || !strings.HasSuffix(o.Key, ".ogg") {
				return nil
			}
			batch = append(batch, o)
			if len(batch) >= c.cfg.Batch {
				return flush()
			}
			return nil
		})
		if err == nil {
			err = flush()
		}
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

func (c *Cron) removeUnreferencedAudio(ctx context.Context, objs []objstore.Object) (int, error) {
	if len(objs) == 0 {
		return 0, nil
	}
	ids := make([]string, len(objs))
	for i, o := range objs {
		ids[i] = strings.TrimSuffix(path.Base(o.Key), ".ogg")
	}
	rows, err := c.pool.Query(ctx, `SELECT audio_uri FROM transmission WHERE id = ANY($1) AND audio_uri IS NOT NULL`, ids)
	if err != nil {
		return 0, err
	}
	uris, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, err
	}
	ref := make(map[string]bool, len(uris))
	for _, u := range uris {
		ref[u] = true
	}
	var orphans []string
	for _, o := range objs {
		if !ref[c.obj.URI(o.Key)] {
			orphans = append(orphans, o.Key)
		}
	}
	n, err := c.obj.Remove(ctx, orphans)
	deleted.WithLabelValues("orphan_audio").Add(float64(n))
	if n > 0 {
		c.log.Warn("orphan audio objects removed", "count", n)
	}
	return n, err
}

// OrphanClips deletes clips/{id}/... objects whose clip row is gone (deleted account, failed
// insert) and that are older than OrphanMinAge.
func (c *Cron) OrphanClips(ctx context.Context) (int, error) {
	if c.obj == nil {
		return 0, nil
	}
	cutoff := c.now().Add(-c.cfg.OrphanMinAge)
	byClip := map[string][]string{}
	err := c.obj.List(ctx, "clips/", func(o objstore.Object) error {
		if o.LastModified.After(cutoff) {
			return nil
		}
		id, _, _ := strings.Cut(strings.TrimPrefix(o.Key, "clips/"), "/")
		byClip[id] = append(byClip[id], o.Key)
		return nil
	})
	if err != nil {
		return 0, err
	}
	var ids []string
	var orphans []string
	for id, keys := range byClip {
		if _, err := uuid.Parse(id); err != nil {
			orphans = append(orphans, keys...) // not a clip id: never ours to keep
			continue
		}
		ids = append(ids, id)
	}
	if len(ids) > 0 {
		rows, err := c.pool.Query(ctx, `SELECT id::text FROM clip WHERE id = ANY($1::uuid[])`, ids)
		if err != nil {
			return 0, err
		}
		live, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return 0, err
		}
		keep := map[string]bool{}
		for _, id := range live {
			keep[id] = true
		}
		for _, id := range ids {
			if !keep[id] {
				orphans = append(orphans, byClip[id]...)
			}
		}
	}
	n, err := c.obj.Remove(ctx, orphans)
	deleted.WithLabelValues("orphan_clip").Add(float64(n))
	return n, err
}

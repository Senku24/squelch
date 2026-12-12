// Package store is the notifier's Postgres access: subscription matching, fan-out decisions and
// the daily cap (push_fanout, push_daily_count), the push ledger, push tokens, entitlements and
// scheduled pushes (trial reminders), plus the scheduler's leader lock.
package store

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/squelch/squelch/services/notifier/internal/policy"
)

// Advisory lock keys (0x5371_0010_xxxx: WP10).
const (
	LockScheduler int64 = 0x537100100001
)

// PG is the Postgres store.
type PG struct{ Pool *pgxpool.Pool }

// Open connects.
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
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &PG{Pool: pool}, nil
}

func (p *PG) Close()                         { p.Pool.Close() }
func (p *PG) Ping(ctx context.Context) error { return p.Pool.Ping(ctx) }

// IsPermanent reports database errors that retrying cannot fix (constraint and data errors):
// the record goes to the dead-letter topic instead of blocking the partition.
func IsPermanent(err error) bool {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		switch pe.Code[:2] {
		case "22", "23": // data exception, integrity constraint violation
			return true
		}
	}
	return false
}

// NewID returns a random (v4) UUID.
func NewID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// ---------- events ----------

// EventState is the database view of an event the notifier is asked to push.
type EventState struct {
	Status      string
	PublishedAt *time.Time
	FeedLegal   *string // feed.legal_status when the event has a feed
	Blocked     bool    // the aircraft is on the block list (LADD / owner / privacy request)
}

// EventState loads an event's status, its feed's legal status and whether its aircraft is blocked.
func (p *PG) EventState(ctx context.Context, id string) (EventState, bool, error) {
	var s EventState
	err := p.Pool.QueryRow(ctx, `
		SELECT e.status::text, e.published_at, f.legal_status::text,
		       e.icao24 IS NOT NULL AND EXISTS (
		         SELECT 1 FROM blocked_aircraft b
		         WHERE b.icao24 = lower(e.icao24)
		            OR b.registration = (SELECT a.registration FROM aircraft a WHERE a.icao24 = lower(e.icao24)))
		FROM event e LEFT JOIN feed f ON f.id = e.feed_id
		WHERE e.id = $1`, id).Scan(&s.Status, &s.PublishedAt, &s.FeedLegal, &s.Blocked)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, false, nil
	}
	return s, err == nil, err
}

// Candidate is a user with at least one subscription whose scope covers the event.
type Candidate struct {
	UserID  string
	Market  string
	Premium bool
	Subs    []policy.Sub
}

// Candidates returns the users whose subscriptions match the event's airport, feed, aircraft
// or type. Deleted users are excluded. Requires a role that bypasses alert_subscription's RLS.
func (p *PG) Candidates(ctx context.Context, ev policy.Event) ([]Candidate, error) {
	rows, err := p.Pool.Query(ctx, `
		SELECT s.user_id::text, u.market::text, s.scope_kind, s.scope_value, s.min_severity::text, s.include_banter,
		       EXISTS (SELECT 1 FROM entitlement en
		               WHERE en.user_id = s.user_id AND en.status IN ('trial', 'active', 'grace')
		                 AND (en.expires_at IS NULL OR en.expires_at > now()))
		FROM alert_subscription s
		JOIN app_user u ON u.id = s.user_id AND u.deleted_at IS NULL
		WHERE (s.scope_kind = 'airport'    AND $1 <> '' AND s.scope_value IN ($1, upper($1)))
		   OR (s.scope_kind = 'feed'       AND $2 <> '' AND s.scope_value = $2)
		   OR (s.scope_kind = 'aircraft'   AND $3 <> '' AND s.scope_value IN ($3, lower($3)))
		   OR (s.scope_kind = 'event_type' AND s.scope_value = $4)
		ORDER BY s.user_id`, ev.AirportICAO, ev.FeedID, ev.Icao24, ev.Type)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Candidate
	for rows.Next() {
		var uid, market string
		var s policy.Sub
		var premium bool
		if err := rows.Scan(&uid, &market, &s.ScopeKind, &s.ScopeValue, &s.MinSeverity, &s.IncludeBanter, &premium); err != nil {
			return nil, err
		}
		if n := len(out); n == 0 || out[n-1].UserID != uid {
			out = append(out, Candidate{UserID: uid, Market: market, Premium: premium})
		}
		out[len(out)-1].Subs = append(out[len(out)-1].Subs, s)
	}
	return out, rows.Err()
}

// ---------- devices and preferences ----------

// Pref is a notification_pref row (zero value when the user saved none).
type Pref struct {
	DailyCap   *int
	QuietStart string
	QuietEnd   string
	TZ         string
}

// Target is everything needed to decide and deliver for one user.
type Target struct {
	Market  string
	Pref    Pref
	Zone    *time.Location // the user's day for the daily cap
	Devices []policy.Device
}

type tokenRow struct {
	user, token, platform string
	qs, qe, tz            *string
}

// Targets loads devices and preferences for users. market gives each user's market (for the
// default zone); users without devices are present with no Devices.
func (p *PG) Targets(ctx context.Context, market map[string]string) (map[string]*Target, error) {
	ids := make([]string, 0, len(market))
	for id := range market {
		ids = append(ids, id)
	}
	out := make(map[string]*Target, len(ids))
	for _, id := range ids {
		out[id] = &Target{Market: market[id]}
	}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := p.Pool.Query(ctx, `
		SELECT user_id::text, daily_cap, coalesce(quiet_start::text, ''), coalesce(quiet_end::text, ''), coalesce(tz, '')
		FROM notification_pref WHERE user_id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var pr Pref
		if err := rows.Scan(&id, &pr.DailyCap, &pr.QuietStart, &pr.QuietEnd, &pr.TZ); err != nil {
			rows.Close()
			return nil, err
		}
		if t := out[id]; t != nil {
			t.Pref = pr
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = p.Pool.Query(ctx, `
		SELECT user_id::text, token, platform, quiet_start::text, quiet_end::text, tz
		FROM push_token WHERE user_id = ANY($1::uuid[]) ORDER BY user_id, token`, ids)
	if err != nil {
		return nil, err
	}
	var toks []tokenRow
	for rows.Next() {
		var r tokenRow
		if err := rows.Scan(&r.user, &r.token, &r.platform, &r.qs, &r.qe, &r.tz); err != nil {
			rows.Close()
			return nil, err
		}
		toks = append(toks, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	deviceTZ := map[string][]string{}
	for _, r := range toks {
		if r.tz != nil {
			deviceTZ[r.user] = append(deviceTZ[r.user], *r.tz)
		}
	}
	for id, t := range out {
		t.Zone = policy.UserZone(t.Pref.TZ, deviceTZ[id], t.Market)
	}
	for _, r := range toks {
		t := out[r.user]
		if t == nil {
			continue
		}
		t.Devices = append(t.Devices, policy.Device{Token: r.token, Platform: r.platform, Quiet: quietFor(r, t)})
	}
	return out, nil
}

// quietFor: the device's own window (in its zone, else the user's), else the user's saved window.
func quietFor(r tokenRow, t *Target) *policy.Quiet {
	if r.qs != nil && r.qe != nil {
		loc := t.Zone
		if r.tz != nil {
			loc = policy.LoadZone(*r.tz, t.Zone)
		}
		if q := makeQuiet(*r.qs, *r.qe, loc); q != nil {
			return q
		}
	}
	if t.Pref.QuietStart != "" && t.Pref.QuietEnd != "" {
		return makeQuiet(t.Pref.QuietStart, t.Pref.QuietEnd, policy.LoadZone(t.Pref.TZ, t.Zone))
	}
	return nil
}

func makeQuiet(start, end string, loc *time.Location) *policy.Quiet {
	s, err1 := policy.ParseClock(start)
	e, err2 := policy.ParseClock(end)
	if err1 != nil || err2 != nil {
		return nil
	}
	return &policy.Quiet{Start: s, End: e, Loc: loc}
}

// UserMarket returns a live user's market.
func (p *PG) UserMarket(ctx context.Context, userID string) (string, bool, error) {
	var m string
	err := p.Pool.QueryRow(ctx, `SELECT market::text FROM app_user WHERE id = $1 AND deleted_at IS NULL`, userID).Scan(&m)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return m, err == nil, err
}

// DeleteToken removes a token APNs or FCM reported as invalid.
func (p *PG) DeleteToken(ctx context.Context, userID, token string) error {
	_, err := p.Pool.Exec(ctx, `DELETE FROM push_token WHERE user_id = $1 AND token = $2`, userID, token)
	return err
}

// ---------- flags ----------

// FlagInt reads an integer flag; ok is false when it is missing or not a number.
func (p *PG) FlagInt(ctx context.Context, key string) (int, bool, error) {
	var raw []byte
	err := p.Pool.QueryRow(ctx, `SELECT value FROM flag WHERE key = $1`, key).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	var f float64
	if json.Unmarshal(raw, &f) != nil {
		return 0, false, nil
	}
	return int(f), true, nil
}

// ---------- fan-out decisions ----------

// Fan-out decisions.
const (
	DecisionPending = "pending"     // counted against the cap; produce push.requests
	DecisionRequeue = "requeue"     // decided earlier but never confirmed queued: produce again
	DecisionDedupe  = "dedupe"      // already handled for this (event, user)
	DecisionCap     = "cap"         // daily cap reached
	DecisionQuiet   = "quiet_hours" // every device is in quiet hours
)

// Decide records the fan-out decision for (event, user) exactly once and atomically consumes
// one unit of the user's daily cap for localDay. Replays return DecisionDedupe (or
// DecisionRequeue when the push was never confirmed queued) and never consume the cap again.
func (p *PG) Decide(ctx context.Context, eventID, userID string, localDay time.Time, dailyCap int, quiet bool) (string, error) {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	outcome := DecisionPending
	if quiet {
		outcome = DecisionQuiet
	}
	var got string
	err = tx.QueryRow(ctx, `
		INSERT INTO push_fanout (event_id, user_id, local_day, outcome) VALUES ($1, $2, $3, $4)
		ON CONFLICT (event_id, user_id) DO NOTHING RETURNING outcome`, eventID, userID, localDay, outcome).Scan(&got)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := tx.QueryRow(ctx, `SELECT outcome FROM push_fanout WHERE event_id = $1 AND user_id = $2`, eventID, userID).Scan(&got); err != nil {
			return "", err
		}
		if got == DecisionPending {
			return DecisionRequeue, nil
		}
		return DecisionDedupe, nil
	}
	if err != nil {
		return "", err
	}
	if quiet {
		return DecisionQuiet, tx.Commit(ctx)
	}
	capped := dailyCap <= 0
	if !capped {
		var n int
		err = tx.QueryRow(ctx, `
			INSERT INTO push_daily_count (user_id, day, sent) VALUES ($1, $2, 1)
			ON CONFLICT (user_id, day) DO UPDATE SET sent = push_daily_count.sent + 1
			WHERE push_daily_count.sent < $3
			RETURNING sent`, userID, localDay, dailyCap).Scan(&n)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			capped = true
		case err != nil:
			return "", err
		}
	}
	if capped {
		if _, err := tx.Exec(ctx, `UPDATE push_fanout SET outcome = 'cap', updated_at = now() WHERE event_id = $1 AND user_id = $2`, eventID, userID); err != nil {
			return "", err
		}
		return DecisionCap, tx.Commit(ctx)
	}
	return DecisionPending, tx.Commit(ctx)
}

// MarkQueued confirms push.requests were produced for these users.
func (p *PG) MarkQueued(ctx context.Context, eventID string, userIDs []string) error {
	if len(userIDs) == 0 {
		return nil
	}
	_, err := p.Pool.Exec(ctx, `
		UPDATE push_fanout SET outcome = 'queued', updated_at = now()
		WHERE event_id = $1 AND user_id = ANY($2::uuid[]) AND outcome = 'pending'`, eventID, userIDs)
	return err
}

// ---------- ledger ----------

// LedgerInsert is the event push ledger: inserted is false when (event, user) was already
// pushed (or attempted). Insert first, then send: a crash loses a push, never duplicates one.
func (p *PG) LedgerInsert(ctx context.Context, eventID, userID string) (bool, error) {
	tag, err := p.Pool.Exec(ctx, `INSERT INTO push_ledger (event_id, user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, eventID, userID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// ClaimScheduled is the ledger for scheduled pushes: it sets sent_at unless the row was already
// sent or cancelled. ok is false when there is nothing to send.
func (p *PG) ClaimScheduled(ctx context.Context, id, userID string) (bool, error) {
	tag, err := p.Pool.Exec(ctx, `
		UPDATE scheduled_push SET sent_at = now(), updated_at = now()
		WHERE id = $1 AND user_id = $2 AND sent_at IS NULL AND cancelled_at IS NULL`, id, userID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// ---------- entitlements and trial reminders ----------

// Entitlement is the user's most recent entitlement.
type Entitlement struct {
	ID          string
	Product     string
	Status      string
	TrialEndsAt *time.Time
	ExpiresAt   *time.Time
	WillRenew   bool
}

// CurrentEntitlement returns the user's latest entitlement (the database is the source of
// truth; entitlement.changes is only the trigger, so replays and reordering are harmless).
func (p *PG) CurrentEntitlement(ctx context.Context, userID string) (Entitlement, bool, error) {
	var e Entitlement
	err := p.Pool.QueryRow(ctx, `
		SELECT id::text, product, status::text, trial_ends_at, expires_at, will_renew
		FROM entitlement WHERE user_id = $1
		ORDER BY last_event_at DESC, updated_at DESC LIMIT 1`, userID).
		Scan(&e.ID, &e.Product, &e.Status, &e.TrialEndsAt, &e.ExpiresAt, &e.WillRenew)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, false, nil
	}
	return e, err == nil, err
}

// ScheduleTrialReminder creates or re-arms the reminder for one trial (unless already sent) and
// cancels reminders of the user's other trials. changed reports whether a row was written.
func (p *PG) ScheduleTrialReminder(ctx context.Context, userID string, e Entitlement, due time.Time) (bool, error) {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
		UPDATE scheduled_push SET cancelled_at = now(), cancel_reason = 'superseded', updated_at = now()
		WHERE user_id = $1 AND kind = 'trial_reminder' AND ref <> $2 AND sent_at IS NULL AND cancelled_at IS NULL`,
		userID, e.ID); err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, `
		INSERT INTO scheduled_push (id, user_id, kind, ref, due_at, trial_ends_at, product)
		VALUES ($1, $2, 'trial_reminder', $3, $4, $5, $6)
		ON CONFLICT (user_id, kind, ref) DO UPDATE
		  SET due_at = EXCLUDED.due_at, trial_ends_at = EXCLUDED.trial_ends_at, product = EXCLUDED.product,
		      cancelled_at = NULL, cancel_reason = NULL, enqueued_at = NULL, updated_at = now()
		WHERE scheduled_push.sent_at IS NULL
		  AND (scheduled_push.cancelled_at IS NOT NULL
		       OR scheduled_push.trial_ends_at IS DISTINCT FROM EXCLUDED.trial_ends_at
		       OR scheduled_push.product IS DISTINCT FROM EXCLUDED.product)`,
		NewID(), userID, e.ID, due, e.TrialEndsAt, e.Product)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, tx.Commit(ctx)
}

// CancelTrialReminders cancels the user's unsent trial reminders.
func (p *PG) CancelTrialReminders(ctx context.Context, userID, reason string) (int64, error) {
	tag, err := p.Pool.Exec(ctx, `
		UPDATE scheduled_push SET cancelled_at = now(), cancel_reason = $2, updated_at = now()
		WHERE user_id = $1 AND kind = 'trial_reminder' AND sent_at IS NULL AND cancelled_at IS NULL`, userID, reason)
	return tag.RowsAffected(), err
}

// Scheduled is a due scheduled_push row.
type Scheduled struct {
	ID          string
	UserID      string
	Kind        string
	Ref         string
	DueAt       time.Time
	TrialEndsAt *time.Time
	Product     string
	Market      string
	Deleted     bool
}

// DueScheduled lists due, unsent, uncancelled rows not produced in the last 10 minutes (a
// request the sender never confirmed is produced again; its ledger dedupes).
func (p *PG) DueScheduled(ctx context.Context, limit int) ([]Scheduled, error) {
	rows, err := p.Pool.Query(ctx, `
		SELECT sp.id::text, sp.user_id::text, sp.kind, sp.ref, sp.due_at, sp.trial_ends_at, coalesce(sp.product, ''),
		       u.market::text, u.deleted_at IS NOT NULL
		FROM scheduled_push sp JOIN app_user u ON u.id = sp.user_id
		WHERE sp.due_at <= now() AND sp.sent_at IS NULL AND sp.cancelled_at IS NULL
		  AND (sp.enqueued_at IS NULL OR sp.enqueued_at < now() - interval '10 minutes')
		ORDER BY sp.due_at LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Scheduled
	for rows.Next() {
		var s Scheduled
		if err := rows.Scan(&s.ID, &s.UserID, &s.Kind, &s.Ref, &s.DueAt, &s.TrialEndsAt, &s.Product, &s.Market, &s.Deleted); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// DeferScheduled moves a reminder past the user's quiet hours.
func (p *PG) DeferScheduled(ctx context.Context, id string, until time.Time) error {
	_, err := p.Pool.Exec(ctx, `UPDATE scheduled_push SET due_at = $2, updated_at = now() WHERE id = $1 AND sent_at IS NULL`, id, until)
	return err
}

// MarkEnqueued records that push.requests was produced for these rows.
func (p *PG) MarkEnqueued(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := p.Pool.Exec(ctx, `UPDATE scheduled_push SET enqueued_at = now(), updated_at = now() WHERE id = ANY($1::uuid[])`, ids)
	return err
}

// CancelScheduled cancels one unsent row.
func (p *PG) CancelScheduled(ctx context.Context, id, reason string) error {
	_, err := p.Pool.Exec(ctx, `
		UPDATE scheduled_push SET cancelled_at = now(), cancel_reason = $2, updated_at = now()
		WHERE id = $1 AND sent_at IS NULL AND cancelled_at IS NULL`, id, reason)
	return err
}

// Cleanup trims bookkeeping past every replay window (topics keep 7 days).
func (p *PG) Cleanup(ctx context.Context) (int64, error) {
	var total int64
	for _, q := range []string{
		`DELETE FROM push_fanout WHERE created_at < now() - interval '8 days'`,
		`DELETE FROM push_daily_count WHERE day < current_date - 3`,
		`DELETE FROM scheduled_push WHERE (sent_at IS NOT NULL OR cancelled_at IS NOT NULL) AND updated_at < now() - interval '90 days'`,
	} {
		tag, err := p.Pool.Exec(ctx, q)
		if err != nil {
			return total, err
		}
		total += tag.RowsAffected()
	}
	return total, nil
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
			<-exited
			c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = conn.Exec(c, `SELECT pg_advisory_unlock($1)`, key)
			conn.Release()
		})
	}
	return release, lostc, true, nil
}

package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ---- admin (WP10, docs/BACKEND.md §5: SSO + role, audit-logged)

var (
	// ErrMarketRestricted: the change would put audio live in a market that may not have it.
	ErrMarketRestricted = errors.New("store: market restricted")
	// ErrSignoffRequired: a Canadian feed goes live only with a counsel sign-off reference.
	ErrSignoffRequired = errors.New("store: legal sign-off required")
	// ErrReasonRequired: disabling (kill switch) needs a reason.
	ErrReasonRequired = errors.New("store: reason required")
)

type txExec interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// auditTx writes one audit_log row inside the caller's transaction.
func auditTx(ctx context.Context, tx txExec, actorID, action, target string, before, after any) error {
	b, err := json.Marshal(before)
	if err != nil {
		return err
	}
	a, err := json.Marshal(after)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO audit_log (actor_id, action, target, before, after) VALUES ($1, $2, $3, $4, $5)`, actorID, action, target, b, a)
	return err
}

// UpsertPrincipal records an SSO admin/reviewer (id = UUIDv5 of issuer and subject).
func (p *PG) UpsertPrincipal(ctx context.Context, id, issuer, subject, email string, roles []string) error {
	var em *string
	if email != "" {
		em = &email
	}
	_, err := p.Pool.Exec(ctx, `
		INSERT INTO admin_principal (id, issuer, subject, email, roles) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (id) DO UPDATE SET email = EXCLUDED.email, roles = EXCLUDED.roles, last_seen_at = now()`,
		id, issuer, subject, em, roles)
	return err
}

// AdminFeed is a feed with its legal state, whatever that state is.
type AdminFeed struct {
	Feed
	Market     string
	KillReason *string
}

// AdminFeeds lists every feed.
func (p *PG) AdminFeeds(ctx context.Context) ([]AdminFeed, error) {
	rows, err := p.Pool.Query(ctx, feedSelect+`, f.market::text, f.kill_reason`+feedFrom+` ORDER BY f.market, a.icao NULLS LAST, f.kind, f.frequency_khz`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AdminFeed
	for rows.Next() {
		var f AdminFeed
		if err := rows.Scan(&f.ID, &f.Label, &f.Kind, &f.FrequencyKHz, &f.AirportICAO, &f.FacilityID, &f.FacilityKind, &f.FacilityIdent,
			&f.FacilityName, &f.LegalStatus, &f.State, &f.Market, &f.KillReason); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// LegalChange is a legal-status change requested by an admin.
type LegalChange struct {
	FeedID, ActorID string
	Status          string // live | pending_legal | disabled
	Reason          string // required for disabled
	SignoffRef      string // required for a Canadian feed going live
}

// SetLegalStatus applies a legal-status change with its audit row in one transaction. The
// schema still rejects any UK/IN feed; the checks here only give clear errors first.
func (p *PG) SetLegalStatus(ctx context.Context, c LegalChange) (changed bool, err error) {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var market, status string
	var reason, signoff *string
	err = tx.QueryRow(ctx, `SELECT market::text, legal_status::text, kill_reason, legal_signoff_ref FROM feed WHERE id = $1 FOR UPDATE`, c.FeedID).
		Scan(&market, &status, &reason, &signoff)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, err
	}
	switch {
	case market != "US" && market != "CA":
		return false, ErrMarketRestricted // cannot exist (CHECK feed_market_audio_allowed); never go live
	case c.Status == "disabled" && c.Reason == "":
		return false, ErrReasonRequired
	case c.Status == "live" && market == "CA" && c.SignoffRef == "" && derefStr(signoff) == "":
		return false, ErrSignoffRequired
	}
	if status == c.Status && (c.Status != "disabled" || derefStr(reason) == c.Reason) {
		return false, nil // idempotent
	}
	var newReason, newSignoff *string
	if c.Status == "disabled" {
		newReason = &c.Reason
	}
	newSignoff = signoff
	if c.SignoffRef != "" {
		newSignoff = &c.SignoffRef
	}
	if _, err := tx.Exec(ctx, `UPDATE feed SET legal_status = $2::legal_status, kill_reason = $3, legal_signoff_ref = $4 WHERE id = $1`,
		c.FeedID, c.Status, newReason, newSignoff); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23514" { // check_violation
			return false, fmt.Errorf("%w: %s", ErrMarketRestricted, pgErr.ConstraintName)
		}
		return false, err
	}
	action := "feed.legal_status"
	if c.Status == "disabled" {
		action = "feed.kill"
	}
	if err := auditTx(ctx, tx, c.ActorID, action, "feed:"+c.FeedID,
		map[string]any{"legal_status": status, "kill_reason": reason, "legal_signoff_ref": signoff},
		map[string]any{"legal_status": c.Status, "kill_reason": newReason, "legal_signoff_ref": newSignoff}); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

// KillSwitch disables every non-disabled feed of one feed, facility (id or ident) or market,
// with one audit row per feed plus one for the bulk action. ErrNotFound when the target
// matches nothing at all.
func (p *PG) KillSwitch(ctx context.Context, actorID, scope, target, reason string) ([]string, error) {
	if reason == "" {
		return nil, ErrReasonRequired
	}
	var where string
	var arg any = target
	switch scope {
	case "feed":
		if _, err := uuid.Parse(target); err != nil {
			return nil, ErrNotFound
		}
		where = `f.id = $1::uuid`
	case "facility":
		if _, err := uuid.Parse(target); err == nil {
			where = `f.facility_id = $1::uuid`
		} else {
			where = `f.facility_id IN (SELECT id FROM facility WHERE upper(ident) = upper($1))`
		}
	case "market":
		if target != "US" && target != "CA" {
			return nil, ErrNotFound // UK/IN have no feeds by law
		}
		where = `f.market = $1::market`
	default:
		return nil, ErrInvalid
	}
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var matched int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM feed f WHERE `+where, arg).Scan(&matched); err != nil {
		return nil, err
	}
	if matched == 0 {
		return nil, ErrNotFound
	}
	rows, err := tx.Query(ctx, `
		WITH prev AS (SELECT f.id, f.legal_status, f.kill_reason FROM feed f WHERE `+where+` AND f.legal_status <> 'disabled' FOR UPDATE)
		UPDATE feed f SET legal_status = 'disabled', kill_reason = $2 FROM prev WHERE f.id = prev.id
		RETURNING f.id::text, prev.legal_status::text, prev.kill_reason`, arg, reason)
	if err != nil {
		return nil, err
	}
	type prev struct {
		id, status string
		reason     *string
	}
	var changed []prev
	for rows.Next() {
		var r prev
		if err := rows.Scan(&r.id, &r.status, &r.reason); err != nil {
			rows.Close()
			return nil, err
		}
		changed = append(changed, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(changed))
	for _, r := range changed {
		ids = append(ids, r.id)
		if err := auditTx(ctx, tx, actorID, "feed.kill", "feed:"+r.id, map[string]any{"legal_status": r.status, "kill_reason": r.reason},
			map[string]any{"legal_status": "disabled", "kill_reason": reason, "scope": scope, "target": target}); err != nil {
			return nil, err
		}
	}
	if err := auditTx(ctx, tx, actorID, "killswitch."+scope, scope+":"+target, nil, map[string]any{"disabled_feed_ids": ids, "reason": reason}); err != nil {
		return nil, err
	}
	return ids, tx.Commit(ctx)
}

// FlagRow is a flag with its last editor.
type FlagRow struct {
	Key       string
	Value     json.RawMessage
	UpdatedBy *string
	UpdatedAt time.Time
}

// AdminFlags lists every flag.
func (p *PG) AdminFlags(ctx context.Context) ([]FlagRow, error) {
	rows, err := p.Pool.Query(ctx, `SELECT key, value::text, updated_by::text, updated_at FROM flag ORDER BY key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FlagRow
	for rows.Next() {
		var f FlagRow
		var v string
		if err := rows.Scan(&f.Key, &v, &f.UpdatedBy, &f.UpdatedAt); err != nil {
			return nil, err
		}
		f.Value = json.RawMessage(v)
		out = append(out, f)
	}
	return out, rows.Err()
}

// SetFlag upserts a flag and audit-logs the before/after values.
func (p *PG) SetFlag(ctx context.Context, actorID, key string, value json.RawMessage) error {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var before *string
	if err := tx.QueryRow(ctx, `SELECT value::text FROM flag WHERE key = $1 FOR UPDATE`, key).Scan(&before); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO flag (key, value, updated_by, updated_at) VALUES ($1, $2, $3, now())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = now()`, key, string(value), actorID); err != nil {
		return err
	}
	var b any
	if before != nil {
		b = json.RawMessage(*before)
	}
	if err := auditTx(ctx, tx, actorID, "flag.set", "flag:"+key, map[string]any{"value": b}, map[string]any{"value": value}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

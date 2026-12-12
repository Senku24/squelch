package entitlements

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// syntheticTxPrefix marks rows reconcile created from the REST API, which does not expose the
// store's original transaction id. A webhook for the same user/product/store replaces them.
const syntheticTxPrefix = "rc:"

// rowState is the part of an entitlement row that the outbox payload carries.
type rowState struct {
	UserID      string
	Product     string
	Status      string
	ExpiresAt   *time.Time
	TrialEndsAt *time.Time
	WillRenew   bool
}

func (a rowState) equal(b rowState) bool {
	return a.UserID == b.UserID && a.Product == b.Product && a.Status == b.Status && a.WillRenew == b.WillRenew &&
		timeEq(a.ExpiresAt, b.ExpiresAt) && timeEq(a.TrialEndsAt, b.TrialEndsAt)
}

func timeEq(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	// Postgres keeps microseconds; RevenueCat sends milliseconds. Compare at ms precision.
	return a.UnixMilli() == b.UnixMilli()
}

// matchedUser is an app_user that one of the RevenueCat ids resolved to.
type matchedUser struct {
	ID       string
	RCUserID *string
	ByID     bool // matched on app_user.id rather than revenuecat_app_user_id
	Cand     string
}

// resolveUsers returns, in candidate order, the live users the RevenueCat ids point at.
func resolveUsers(ctx context.Context, q pgx.Tx, cands []string) ([]matchedUser, error) {
	cands = uniqueNonEmpty(cands)
	if len(cands) == 0 {
		return nil, nil
	}
	var uuids []string
	for _, c := range cands {
		if isUUID(c) {
			uuids = append(uuids, c)
		}
	}
	rows, err := q.Query(ctx, `
		SELECT id::text, revenuecat_app_user_id
		FROM app_user
		WHERE deleted_at IS NULL
		  AND (id = ANY($1::uuid[]) OR revenuecat_app_user_id = ANY($2::text[]))`,
		uuids, cands)
	if err != nil {
		return nil, fmt.Errorf("resolve user: %w", err)
	}
	type u struct {
		id   string
		rcid *string
	}
	found, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (u, error) {
		var x u
		err := r.Scan(&x.id, &x.rcid)
		return x, err
	})
	if err != nil {
		return nil, fmt.Errorf("resolve user: %w", err)
	}
	var out []matchedUser
	seen := map[string]bool{}
	for _, c := range cands {
		for _, f := range found {
			if seen[f.id] {
				continue
			}
			byID := strings.EqualFold(f.id, c)
			if byID || (f.rcid != nil && *f.rcid == c) {
				seen[f.id] = true
				out = append(out, matchedUser{ID: f.id, RCUserID: f.rcid, ByID: byID, Cand: c})
			}
		}
	}
	return out, nil
}

// upsertEntitlement applies d for userID unless a newer event already shaped the row. It reports
// the new state when the row was inserted or its payload fields changed.
func upsertEntitlement(ctx context.Context, tx pgx.Tx, userID string, d decision) (*rowState, error) {
	var prev *rowState
	var prevAt time.Time
	var p rowState
	err := tx.QueryRow(ctx, `
		SELECT user_id::text, product, status::text, expires_at, trial_ends_at, will_renew, last_event_at
		FROM entitlement
		WHERE store = $1::store AND original_transaction_id = $2
		FOR UPDATE`, d.Store, d.OrigTxID).
		Scan(&p.UserID, &p.Product, &p.Status, &p.ExpiresAt, &p.TrialEndsAt, &p.WillRenew, &prevAt)
	switch {
	case err == nil:
		prev = &p
		if !prevAt.Before(d.EventAt) {
			return nil, nil // stale or replayed: ignore older (docs/BACKEND.md §4)
		}
	case errors.Is(err, pgx.ErrNoRows):
	default:
		return nil, fmt.Errorf("read entitlement: %w", err)
	}

	next := rowState{UserID: userID, Product: d.Product, Status: d.Status, ExpiresAt: d.ExpiresAt, TrialEndsAt: d.TrialEndsAt, WillRenew: d.WillRenew}
	var inserted bool
	err = tx.QueryRow(ctx, `
		INSERT INTO entitlement (id, user_id, product, status, store, original_transaction_id,
		                         expires_at, last_event_at, trial_ends_at, will_renew, updated_at)
		VALUES (gen_random_uuid(), $1::uuid, $2, $3::entitlement_status, $4::store, $5, $6, $7, $8, $9, now())
		ON CONFLICT (store, original_transaction_id) DO UPDATE SET
		  user_id       = EXCLUDED.user_id,
		  product       = EXCLUDED.product,
		  status        = EXCLUDED.status,
		  expires_at    = EXCLUDED.expires_at,
		  last_event_at = EXCLUDED.last_event_at,
		  trial_ends_at = EXCLUDED.trial_ends_at,
		  will_renew    = EXCLUDED.will_renew,
		  updated_at    = now()
		WHERE entitlement.last_event_at < EXCLUDED.last_event_at
		RETURNING (xmax = 0)`,
		userID, d.Product, d.Status, d.Store, d.OrigTxID, d.ExpiresAt, d.EventAt, d.TrialEndsAt, d.WillRenew).Scan(&inserted)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil // a concurrent newer event won the race
	}
	if err != nil {
		return nil, fmt.Errorf("upsert entitlement: %w", err)
	}

	// A real store row supersedes any row reconcile synthesised for the same purchase.
	if _, err := tx.Exec(ctx, `
		DELETE FROM entitlement
		WHERE user_id = $1::uuid AND product = $2 AND store = $3::store
		  AND original_transaction_id LIKE 'rc:%' AND original_transaction_id <> $4`,
		userID, d.Product, d.Store, d.OrigTxID); err != nil {
		return nil, fmt.Errorf("drop synthetic entitlement: %w", err)
	}

	if prev != nil && prev.equal(next) {
		return nil, nil
	}
	return &next, nil
}

// changePayload is the entitlement.changes message (contracts/examples/topics/entitlement.changes.json).
type changePayload struct {
	SchemaVersion int     `json:"schema_version"`
	UserID        string  `json:"user_id"`
	Product       string  `json:"product"`
	Status        string  `json:"status"`
	ExpiresAt     *string `json:"expires_at"`
	TrialEndsAt   *string `json:"trial_ends_at"`
	WillRenew     bool    `json:"will_renew"`
}

const isoMillis = "2006-01-02T15:04:05.000Z07:00"

func isoPtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format(isoMillis)
	return &s
}

func marshalChange(s rowState) ([]byte, error) {
	return json.Marshal(changePayload{
		SchemaVersion: 1,
		UserID:        s.UserID,
		Product:       s.Product,
		Status:        s.Status,
		ExpiresAt:     isoPtr(s.ExpiresAt),
		TrialEndsAt:   isoPtr(s.TrialEndsAt),
		WillRenew:     s.WillRenew,
	})
}

// writeOutbox records an entitlement.changes message in the same transaction as the row change.
func writeOutbox(ctx context.Context, tx pgx.Tx, s rowState) error {
	b, err := marshalChange(s)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO outbox (topic, key, payload) VALUES ($1, $2, $3::jsonb)`,
		Topic, s.UserID, string(b)); err != nil {
		return fmt.Errorf("write outbox: %w", err)
	}
	return nil
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
				return false
			}
		}
	}
	return true
}

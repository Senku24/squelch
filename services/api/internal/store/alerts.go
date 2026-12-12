package store

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ---- alerts and push tokens (WP10). Read by services/notifier.

// AlertSub is one alert_subscription row.
type AlertSub struct {
	ScopeKind, ScopeValue string
	MinSeverity           string // low | medium | high
	IncludeBanter         bool
}

// AlertPrefs is the alert_preference row (defaults when absent).
type AlertPrefs struct {
	DailyCap              int
	QuietStart, QuietEnd  *string // "HH:MM"
	TZ                    *string
	HasQuiet, Initialized bool
}

// DefaultDailyCap is the per-user push cap when the user never set one (flag daily_push_cap).
const DefaultDailyCap = 5

// asUser runs fn in a transaction with app.user_id set, so row-level security policies on
// user-owned tables (alert_subscription, alert_preference) apply even for a non-owner role.
func (p *PG) asUser(ctx context.Context, userID string, fn func(pgx.Tx) error) error {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, `SELECT set_config('app.user_id', $1, true)`, userID); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Alerts returns the user's subscriptions and preferences.
func (p *PG) Alerts(ctx context.Context, userID string) ([]AlertSub, AlertPrefs, error) {
	subs := []AlertSub{}
	prefs := AlertPrefs{DailyCap: DefaultDailyCap}
	err := p.asUser(ctx, userID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT scope_kind, scope_value, min_severity::text, include_banter FROM alert_subscription
			WHERE user_id = $1 ORDER BY scope_kind, scope_value`, userID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var s AlertSub
			if err := rows.Scan(&s.ScopeKind, &s.ScopeValue, &s.MinSeverity, &s.IncludeBanter); err != nil {
				rows.Close()
				return err
			}
			subs = append(subs, s)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `SELECT daily_cap, to_char(quiet_start, 'HH24:MI'), to_char(quiet_end, 'HH24:MI'), tz
			FROM alert_preference WHERE user_id = $1`, userID).Scan(&prefs.DailyCap, &prefs.QuietStart, &prefs.QuietEnd, &prefs.TZ)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		prefs.Initialized, prefs.HasQuiet = true, prefs.QuietStart != nil
		return err
	})
	return subs, prefs, err
}

// AlertUpdate replaces what PUT /v1/alerts sends. Nil fields are left unchanged.
type AlertUpdate struct {
	Subs     *[]AlertSub
	DailyCap *int
	// Quiet: SetQuiet true with nil Start/End clears quiet hours.
	SetQuiet             bool
	QuietStart, QuietEnd *string
	TZ                   *string
}

// SaveAlerts applies an update atomically and mirrors quiet hours onto every push token.
func (p *PG) SaveAlerts(ctx context.Context, userID string, u AlertUpdate) error {
	return p.asUser(ctx, userID, func(tx pgx.Tx) error {
		if u.Subs != nil {
			if _, err := tx.Exec(ctx, `DELETE FROM alert_subscription WHERE user_id = $1`, userID); err != nil {
				return err
			}
			for _, s := range *u.Subs {
				if _, err := tx.Exec(ctx, `INSERT INTO alert_subscription (id, user_id, scope_kind, scope_value, min_severity, include_banter)
					VALUES ($1, $2, $3, $4, $5::severity, $6) ON CONFLICT (user_id, scope_kind, scope_value) DO UPDATE
					SET min_severity = EXCLUDED.min_severity, include_banter = EXCLUDED.include_banter`,
					uuid.Must(uuid.NewV7()).String(), userID, s.ScopeKind, s.ScopeValue, s.MinSeverity, s.IncludeBanter); err != nil {
					return err
				}
			}
		}
		if u.DailyCap == nil && !u.SetQuiet {
			return nil
		}
		if _, err := tx.Exec(ctx, `INSERT INTO alert_preference (user_id) VALUES ($1) ON CONFLICT (user_id) DO NOTHING`, userID); err != nil {
			return err
		}
		if u.DailyCap != nil {
			if _, err := tx.Exec(ctx, `UPDATE alert_preference SET daily_cap = $2, updated_at = now() WHERE user_id = $1`, userID, *u.DailyCap); err != nil {
				return err
			}
		}
		if u.SetQuiet {
			if _, err := tx.Exec(ctx, `UPDATE alert_preference SET quiet_start = $2::time, quiet_end = $3::time, tz = $4, updated_at = now() WHERE user_id = $1`,
				userID, u.QuietStart, u.QuietEnd, u.TZ); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE push_token SET quiet_start = $2::time, quiet_end = $3::time, tz = $4 WHERE user_id = $1`,
				userID, u.QuietStart, u.QuietEnd, u.TZ); err != nil {
				return err
			}
		}
		return nil
	})
}

// SavePushToken registers a device token (ios = APNs, android = FCM). A token belongs to one
// account: it is removed from any other user first (reinstall, sign-in on a shared device), so a
// push never reaches the wrong account. Quiet hours are copied from alert_preference.
func (p *PG) SavePushToken(ctx context.Context, userID, token, platform string) error {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, `DELETE FROM push_token WHERE token = $2 AND user_id <> $1`, userID, token); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO push_token (user_id, token, platform, quiet_start, quiet_end, tz)
		SELECT $1, $2, $3, ap.quiet_start, ap.quiet_end, ap.tz
		FROM (SELECT 1) one LEFT JOIN alert_preference ap ON ap.user_id = $1
		ON CONFLICT (user_id, token) DO UPDATE SET platform = EXCLUDED.platform,
			quiet_start = EXCLUDED.quiet_start, quiet_end = EXCLUDED.quiet_end, tz = EXCLUDED.tz`, userID, token, platform); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// AirportExists reports whether an airport ICAO is known.
func (p *PG) AirportExists(ctx context.Context, icao string) (bool, error) {
	var ok bool
	err := p.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM airport WHERE icao = $1)`, icao).Scan(&ok)
	return ok, err
}

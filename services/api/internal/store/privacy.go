package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// ---- privacy (WP15: PIPEDA, UK GDPR, India DPDP)

// Deletion is what DeleteUser removed.
type Deletion struct {
	AlreadyDeleted bool
	ObjectURIs     []string         // clip objects to delete from storage (best effort; orphan cleanup backs it up)
	Counts         map[string]int64 // rows deleted per table
	Entitlements   int64            // entitlement rows retained (financial records)
}

// userOwned are the per-user tables erased on deletion, in FK-safe order.
var userOwned = []string{
	"alert_subscription", "push_token", "push_ledger", "lesson_progress", "listening_session",
	"stamp_award", "airport_request", "usage_counter", "refresh_token",
}

// DeleteUser erases a user's personal data in one transaction and anonymises the account row.
// Clips, alerts, push tokens, lesson progress, listening history, stamps, airport votes, replay
// counters and refresh tokens (all sessions) are deleted. Entitlement rows are financial
// records kept for tax law: they stay attached to the anonymised row, which loses its device
// id, account subject, email, RevenueCat id and home feed. Idempotent; the audit_log entry is
// written once. ErrNotFound for an unknown user.
func (p *PG) DeleteUser(ctx context.Context, userID string) (Deletion, error) {
	d := Deletion{Counts: map[string]int64{}}
	err := pgx.BeginFunc(ctx, p.Pool, func(tx pgx.Tx) error {
		var deletedAt *time.Time
		err := tx.QueryRow(ctx, `SELECT deleted_at FROM app_user WHERE id = $1 FOR UPDATE`, userID).Scan(&deletedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		d.AlreadyDeleted = deletedAt != nil
		rows, err := tx.Query(ctx, `DELETE FROM clip WHERE user_id = $1 RETURNING audio_uri, video_uri`, userID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var a, v *string
			if err := rows.Scan(&a, &v); err != nil {
				rows.Close()
				return err
			}
			d.Counts["clip"]++
			for _, u := range []*string{a, v} {
				if u != nil {
					d.ObjectURIs = append(d.ObjectURIs, *u)
				}
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, t := range userOwned {
			tag, err := tx.Exec(ctx, `DELETE FROM `+t+` WHERE user_id = $1`, userID)
			if err != nil {
				return err
			}
			d.Counts[t] = tag.RowsAffected()
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM entitlement WHERE user_id = $1`, userID).Scan(&d.Entitlements); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE app_user SET device_id = 'deleted:' || id::text, account_sub = NULL, email = NULL, revenuecat_app_user_id = NULL,
			  home_feed_id = NULL, home_feed_changed_at = NULL, deleted_at = coalesce(deleted_at, now())
			WHERE id = $1`, userID); err != nil {
			return err
		}
		if d.AlreadyDeleted {
			return nil
		}
		before, _ := json.Marshal(d.Counts)
		after, _ := json.Marshal(map[string]any{"anonymised": true, "entitlements_retained": d.Entitlements})
		_, err = tx.Exec(ctx, `INSERT INTO audit_log (actor_id, action, target, before, after) VALUES ($1, 'user.delete', $2, $3, $4)`,
			userID, "app_user:"+userID, before, after)
		return err
	})
	return d, err
}

// ExportUser returns every row held about the user as JSON-ready values (data access request).
// ErrNotFound for unknown or deleted users.
func (p *PG) ExportUser(ctx context.Context, userID string) (map[string]any, error) {
	var raw []byte
	err := p.Pool.QueryRow(ctx, `
		SELECT jsonb_build_object(
		  'user', jsonb_build_object('id', u.id, 'market', u.market, 'email', u.email, 'account_subject', u.account_sub,
		          'device_id', u.device_id, 'revenuecat_app_user_id', u.revenuecat_app_user_id,
		          'home_feed_id', u.home_feed_id, 'home_feed_changed_at', u.home_feed_changed_at, 'created_at', u.created_at),
		  'entitlements', (SELECT coalesce(jsonb_agg(jsonb_build_object('product', e.product, 'status', e.status, 'store', e.store,
		          'expires_at', e.expires_at, 'trial_ends_at', e.trial_ends_at, 'will_renew', e.will_renew, 'updated_at', e.updated_at)
		          ORDER BY e.last_event_at), '[]'::jsonb) FROM entitlement e WHERE e.user_id = u.id),
		  'clips', (SELECT coalesce(jsonb_agg(jsonb_build_object('id', c.id, 'feed_id', c.feed_id, 'from', c.from_ts, 'to', c.to_ts,
		          'share_slug', c.share_slug, 'status', c.status, 'with_video', c.with_video, 'expires_at', c.expires_at, 'created_at', c.created_at)
		          ORDER BY c.created_at), '[]'::jsonb) FROM clip c WHERE c.user_id = u.id),
		  'alert_subscriptions', (SELECT coalesce(jsonb_agg(jsonb_build_object('scope_kind', a.scope_kind, 'scope_value', a.scope_value,
		          'min_severity', a.min_severity, 'include_banter', a.include_banter)), '[]'::jsonb) FROM alert_subscription a WHERE a.user_id = u.id),
		  'push_tokens', (SELECT coalesce(jsonb_agg(jsonb_build_object('platform', t.platform, 'token_suffix', right(t.token, 6),
		          'quiet_start', t.quiet_start, 'quiet_end', t.quiet_end, 'tz', t.tz)), '[]'::jsonb) FROM push_token t WHERE t.user_id = u.id),
		  'pushes_received', (SELECT coalesce(jsonb_agg(jsonb_build_object('event_id', l.event_id, 'sent_at', l.sent_at) ORDER BY l.sent_at), '[]'::jsonb)
		          FROM push_ledger l WHERE l.user_id = u.id),
		  'lesson_progress', (SELECT coalesce(jsonb_agg(jsonb_build_object('lesson_id', lp.lesson_id, 'step', lp.step, 'completed_at', lp.completed_at)
		          ORDER BY lp.lesson_id), '[]'::jsonb) FROM lesson_progress lp WHERE lp.user_id = u.id),
		  'listening_sessions', (SELECT coalesce(jsonb_agg(jsonb_build_object('id', s.id, 'feed_id', s.feed_id, 'started_at', s.started_at,
		          'ended_at', s.ended_at, 'tz', s.tz) ORDER BY s.started_at), '[]'::jsonb) FROM listening_session s WHERE s.user_id = u.id),
		  'stamps', (SELECT coalesce(jsonb_agg(jsonb_build_object('stamp_id', sa.stamp_id, 'awarded_at', sa.awarded_at) ORDER BY sa.awarded_at), '[]'::jsonb)
		          FROM stamp_award sa WHERE sa.user_id = u.id),
		  'airport_requests', (SELECT coalesce(jsonb_agg(jsonb_build_object('airport_icao', r.airport_icao, 'created_at', r.created_at)
		          ORDER BY r.created_at), '[]'::jsonb) FROM airport_request r WHERE r.user_id = u.id),
		  'replay_usage', (SELECT coalesce(jsonb_agg(jsonb_build_object('day', uc.day, 'replays_used', uc.replays_used) ORDER BY uc.day), '[]'::jsonb)
		          FROM usage_counter uc WHERE uc.user_id = u.id)
		)
		FROM app_user u WHERE u.id = $1 AND u.deleted_at IS NULL`, userID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

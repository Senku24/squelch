package entitlements

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/squelch/squelch/services/api/internal/problem"
)

// WebhookHandler serves POST /v1/webhooks/revenuecat.
//
// 200: accepted (applied, duplicate, stale, unknown user or unsupported product: all final).
// 400: body is not a RevenueCat event. 401: bad or missing bearer secret.
// 500: database error; RevenueCat retries.
func (s *Service) WebhookHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !s.authorized(r.Header.Get("Authorization")) {
			webhooksTotal.WithLabelValues("OTHER", resUnauthorized).Inc()
			problem.Write(w, http.StatusUnauthorized, problem.Unauthorized, "missing or invalid webhook secret")
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
		if err != nil {
			webhooksTotal.WithLabelValues("OTHER", resBadRequest).Inc()
			problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "unreadable body")
			return
		}
		var wb webhookBody
		if err := json.Unmarshal(body, &wb); err != nil || wb.Event.ID == "" || wb.Event.Type == "" {
			webhooksTotal.WithLabelValues("OTHER", resBadRequest).Inc()
			problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "malformed RevenueCat event")
			return
		}
		ev := wb.Event
		result, err := s.handleEvent(r.Context(), ev, body)
		webhooksTotal.WithLabelValues(typeLabel(ev.Type), result).Inc()
		log := s.log.With("rc_event_id", ev.ID, "rc_event_type", ev.Type, "result", result)
		if err != nil {
			log.Error("revenuecat webhook failed", "err", err)
			problem.Write(w, http.StatusInternalServerError, problem.Unavailable, "temporary failure; retry")
			return
		}
		log.Info("revenuecat webhook")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
}

func (s *Service) authorized(header string) bool {
	if s.cfg.WebhookSecret == "" {
		return false // fail closed when unconfigured
	}
	want := "Bearer " + s.cfg.WebhookSecret
	return subtle.ConstantTimeCompare([]byte(header), []byte(want)) == 1
}

// handleEvent applies one event in a single transaction and returns the metric result.
func (s *Service) handleEvent(ctx context.Context, ev rcEvent, raw []byte) (string, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return resError, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	tag, err := tx.Exec(ctx,
		`INSERT INTO store_event (event_id, payload) VALUES ($1, $2::jsonb) ON CONFLICT (event_id) DO NOTHING`,
		ev.ID, string(raw))
	if err != nil {
		return resError, fmt.Errorf("store event: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return resDuplicate, nil // already processed: nothing else happens
	}

	result, err := s.apply(ctx, tx, ev)
	if err != nil {
		return resError, err
	}
	if err := tx.Commit(ctx); err != nil {
		return resError, fmt.Errorf("commit: %w", err)
	}
	return result, nil
}

func (s *Service) apply(ctx context.Context, tx pgx.Tx, ev rcEvent) (string, error) {
	now := s.now()
	d, skip := decide(ev, now)
	switch skip {
	case skipNone:
	case skipInfoOnly:
		if ev.Type == "SUBSCRIBER_ALIAS" {
			if err := s.recordAlias(ctx, tx, ev); err != nil {
				return resError, err
			}
		}
		return resStored, nil
	case skipTransferOnly:
		return s.applyTransfer(ctx, tx, ev, now)
	default:
		s.log.Warn("revenuecat event skipped", "rc_event_id", ev.ID, "reason", skip,
			"product_id", ev.ProductID, "store", ev.Store)
		return resSkipped, nil
	}

	users, err := resolveUsers(ctx, tx, ev.candidates())
	if err != nil {
		return resError, err
	}
	if len(users) == 0 {
		// Kept in store_event; reconcile picks the purchase up once the user is linked.
		s.log.Warn("revenuecat event for unknown user", "rc_event_id", ev.ID)
		return resUnknownUser, nil
	}
	changed, err := upsertEntitlement(ctx, tx, users[0].ID, d)
	if err != nil {
		return resError, err
	}
	if changed == nil {
		return resUnchanged, nil
	}
	if err := writeOutbox(ctx, tx, *changed); err != nil {
		return resError, err
	}
	return resApplied, nil
}

// recordAlias stores a RevenueCat id on a user found by its own uuid, so later events and
// reconcile can use either id.
func (s *Service) recordAlias(ctx context.Context, tx pgx.Tx, ev rcEvent) error {
	users, err := resolveUsers(ctx, tx, ev.candidates())
	if err != nil || len(users) == 0 {
		return err
	}
	u := users[0]
	if !u.ByID || u.RCUserID != nil {
		return nil
	}
	matched := map[string]bool{}
	for _, m := range users {
		matched[m.Cand] = true
		matched[m.ID] = true
	}
	for _, c := range []string{ev.OriginalAppUserID, ev.AppUserID} {
		if c == "" || matched[c] {
			continue
		}
		_, err := tx.Exec(ctx, `
			UPDATE app_user SET revenuecat_app_user_id = $2
			WHERE id = $1::uuid AND revenuecat_app_user_id IS NULL
			  AND NOT EXISTS (SELECT 1 FROM app_user WHERE revenuecat_app_user_id = $2)`, u.ID, c)
		if err != nil {
			return fmt.Errorf("record alias: %w", err)
		}
		return nil
	}
	return nil
}

// applyTransfer moves entitlements when RevenueCat transfers purchases between app users
// (TRANSFER events carry transferred_from / transferred_to and no product).
func (s *Service) applyTransfer(ctx context.Context, tx pgx.Tx, ev rcEvent, now time.Time) (string, error) {
	to, err := resolveUsers(ctx, tx, ev.TransferredTo)
	if err != nil {
		return resError, err
	}
	from, err := resolveUsers(ctx, tx, ev.TransferredFrom)
	if err != nil {
		return resError, err
	}
	if len(to) == 0 || len(from) == 0 {
		s.log.Warn("revenuecat transfer with unknown user", "rc_event_id", ev.ID,
			"to_known", len(to) > 0, "from_known", len(from) > 0)
		return resUnknownUser, nil
	}
	fromIDs := make([]string, 0, len(from))
	for _, f := range from {
		if f.ID != to[0].ID {
			fromIDs = append(fromIDs, f.ID)
		}
	}
	rows, err := tx.Query(ctx, `
		UPDATE entitlement SET user_id = $1::uuid, last_event_at = $3, updated_at = now()
		WHERE user_id = ANY($2::uuid[]) AND last_event_at < $3
		RETURNING user_id::text, product, status::text, expires_at, trial_ends_at, will_renew`,
		to[0].ID, fromIDs, ev.eventAt(now))
	if err != nil {
		return resError, fmt.Errorf("transfer: %w", err)
	}
	moved, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (rowState, error) {
		var st rowState
		err := r.Scan(&st.UserID, &st.Product, &st.Status, &st.ExpiresAt, &st.TrialEndsAt, &st.WillRenew)
		return st, err
	})
	if err != nil {
		return resError, fmt.Errorf("transfer: %w", err)
	}
	for _, st := range moved {
		if err := writeOutbox(ctx, tx, st); err != nil {
			return resError, err
		}
	}
	if len(moved) == 0 {
		return resUnchanged, nil
	}
	return resApplied, nil
}

var errRetryLater = errors.New("revenuecat: retry later")

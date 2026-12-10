package entitlements

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Advisory lock keys: one reconcile pass and one outbox drainer at a time across replicas.
const (
	reconcileLockKey int64 = 0x5371_0006_0001
	outboxLockKey    int64 = 0x5371_0006_0002
)

const (
	reconcileBatch       = 200
	reconcileLookback    = 35 * 24 * time.Hour // rows that expired longer ago are left alone
	reconcileMaxFailures = 5                   // consecutive upstream failures abort a pass
	expiryTolerance      = time.Second         // REST dates have second precision, webhooks ms
)

// subscriberResponse is the RevenueCat REST v1 GET /v1/subscribers/{id} body (fields we use).
type subscriberResponse struct {
	Subscriber struct {
		OriginalAppUserID string                    `json:"original_app_user_id"`
		Subscriptions     map[string]rcSubscription `json:"subscriptions"`
		NonSubscriptions  map[string][]rcNonSub     `json:"non_subscriptions"`
	} `json:"subscriber"`
}

type rcSubscription struct {
	ExpiresDate             *time.Time `json:"expires_date"`
	PurchaseDate            *time.Time `json:"purchase_date"`
	OriginalPurchaseDate    *time.Time `json:"original_purchase_date"`
	PeriodType              string     `json:"period_type"`
	Store                   string     `json:"store"`
	BillingIssuesDetectedAt *time.Time `json:"billing_issues_detected_at"`
	GracePeriodExpiresDate  *time.Time `json:"grace_period_expires_date"`
	RefundedAt              *time.Time `json:"refunded_at"`
	UnsubscribeDetectedAt   *time.Time `json:"unsubscribe_detected_at"`
}

type rcNonSub struct {
	ID           string     `json:"id"`
	PurchaseDate *time.Time `json:"purchase_date"`
	Store        string     `json:"store"`
	RefundedAt   *time.Time `json:"refunded_at"`
}

type prodStore struct{ Product, Store string }

// desiredState is what RevenueCat says one (product, store) entitlement should be.
type desiredState struct {
	Status      string
	ExpiresAt   *time.Time
	TrialEndsAt *time.Time
	WillRenew   bool   // subscriptions: no unsubscribe detected; never for one-off purchases
	SynthTx     string // original_transaction_id to use if we have no row at all
}

// desiredFromSubscriber turns a RevenueCat subscriber into desired rows keyed by product+store.
// When several store products map to one of ours, the one with the latest expiry wins.
func desiredFromSubscriber(resp subscriberResponse, now time.Time) map[prodStore]desiredState {
	out := map[prodStore]desiredState{}
	put := func(k prodStore, d desiredState) {
		if cur, ok := out[k]; ok && !laterExpiry(d.ExpiresAt, cur.ExpiresAt) {
			return
		}
		out[k] = d
	}
	for productID, sub := range resp.Subscriber.Subscriptions {
		k := prodStore{productFor(productID), storeFor(sub.Store)}
		if k.Product == "" || k.Store == "" {
			continue
		}
		d := desiredState{ExpiresAt: utcPtr(sub.ExpiresDate)}
		trial := strings.EqualFold(sub.PeriodType, "trial")
		if trial {
			d.TrialEndsAt = d.ExpiresAt
		}
		switch {
		case sub.RefundedAt != nil:
			d.Status = statusRefunded
		case sub.ExpiresDate == nil:
			d.Status = statusActive // non-expiring (e.g. lifetime promotional)
		case sub.ExpiresDate.After(now):
			switch {
			case trial:
				d.Status = statusTrial
			case sub.BillingIssuesDetectedAt != nil:
				d.Status = statusGrace
			default:
				d.Status = statusActive
			}
		case sub.GracePeriodExpiresDate != nil && sub.GracePeriodExpiresDate.After(now):
			d.Status = statusGrace
			d.ExpiresAt = utcPtr(sub.GracePeriodExpiresDate)
		default:
			d.Status = statusExpired
		}
		d.WillRenew = sub.UnsubscribeDetectedAt == nil && d.Status != statusRefunded && d.Status != statusExpired
		start := sub.OriginalPurchaseDate
		if start == nil {
			start = sub.PurchaseDate
		}
		d.SynthTx = syntheticTxPrefix + productID
		if start != nil {
			d.SynthTx += ":" + strconv.FormatInt(start.UnixMilli(), 10)
		}
		put(k, d)
	}
	for productID, purchases := range resp.Subscriber.NonSubscriptions {
		if productFor(productID) != "flight_pass" {
			continue
		}
		for _, p := range purchases {
			k := prodStore{"flight_pass", storeFor(p.Store)}
			if k.Store == "" || p.PurchaseDate == nil {
				continue
			}
			exp := p.PurchaseDate.UTC().Add(flightPassDuration)
			d := desiredState{ExpiresAt: &exp, Status: statusActive}
			switch {
			case p.RefundedAt != nil:
				d.Status = statusRefunded
			case !exp.After(now):
				d.Status = statusExpired
			}
			d.SynthTx = syntheticTxPrefix + productID + ":" + p.ID
			put(k, d)
		}
	}
	return out
}

// laterExpiry reports whether a expires after b (nil means never expires).
func laterExpiry(a, b *time.Time) bool {
	switch {
	case a == nil:
		return b != nil
	case b == nil:
		return false
	default:
		return a.After(*b)
	}
}

// effectiveStatus folds "active but past expiry" into expired so a lapsed flight pass is not a
// mismatch every day.
func effectiveStatus(status string, exp *time.Time, now time.Time) string {
	if (status == statusTrial || status == statusActive || status == statusGrace) && exp != nil && !exp.After(now) {
		return statusExpired
	}
	return status
}

// sameEntitlement compares our row with RevenueCat's view.
func sameEntitlement(status string, exp *time.Time, want desiredState, now time.Time) bool {
	a, b := effectiveStatus(status, exp, now), effectiveStatus(want.Status, want.ExpiresAt, now)
	if a != b {
		return false
	}
	if a == statusExpired || a == statusRefunded {
		return true // no access either way; the exact date does not matter
	}
	if exp == nil || want.ExpiresAt == nil {
		return exp == nil && want.ExpiresAt == nil
	}
	d := exp.Sub(*want.ExpiresAt)
	return d < expiryTolerance && d > -expiryTolerance
}

type ourRow struct {
	ID          string
	Product     string
	Store       string
	Status      string
	ExpiresAt   *time.Time
	TrialEndsAt *time.Time
	LastEventAt time.Time
	OrigTxID    string
}

// ReconcileUser compares the user's entitlements with RevenueCat and fixes drift. Safe to call
// on session refresh; the caller should run it with a timeout and not wait on it.
func (s *Service) ReconcileUser(ctx context.Context, userID string) error {
	if s.cfg.APIKey == "" {
		s.noKeyOnce.Do(func() { s.log.Warn("REVENUECAT_API_KEY not set; entitlement reconcile disabled") })
		return nil
	}
	var rcID *string
	err := s.pool.QueryRow(ctx,
		`SELECT revenuecat_app_user_id FROM app_user WHERE id = $1::uuid AND deleted_at IS NULL`, userID).Scan(&rcID)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("reconcile: user %s not found", userID)
	}
	if err != nil {
		return fmt.Errorf("reconcile: load user: %w", err)
	}
	appUserID := userID
	if rcID != nil && *rcID != "" {
		appUserID = *rcID
	}
	resp, err := s.fetchSubscriber(ctx, appUserID)
	if err != nil {
		return err
	}
	now := s.now()
	want := desiredFromSubscriber(resp, now)

	rows, err := s.pool.Query(ctx, `
		SELECT id::text, product, store::text, status::text, expires_at, trial_ends_at, last_event_at,
		       original_transaction_id
		FROM entitlement
		WHERE user_id = $1::uuid
		ORDER BY (original_transaction_id LIKE 'rc:%'), last_event_at DESC`, userID)
	if err != nil {
		return fmt.Errorf("reconcile: load rows: %w", err)
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (ourRow, error) {
		var o ourRow
		err := r.Scan(&o.ID, &o.Product, &o.Store, &o.Status, &o.ExpiresAt, &o.TrialEndsAt, &o.LastEventAt, &o.OrigTxID)
		return o, err
	})
	if err != nil {
		return fmt.Errorf("reconcile: load rows: %w", err)
	}
	latest := map[prodStore]ourRow{}
	for _, o := range all { // ordered: real rows first, newest first
		k := prodStore{o.Product, o.Store}
		if _, ok := latest[k]; !ok {
			latest[k] = o
		}
	}

	log := s.log.With("user_id", userID)
	for k, d := range want {
		row, ok := latest[k]
		switch {
		case !ok && !isActive(d.Status, d.ExpiresAt, now):
			continue // nothing to grant
		case !ok:
			mismatchTotal.Inc()
			log.Warn("entitlement missing; creating from RevenueCat", "product", k.Product, "store", k.Store, "status", d.Status)
			if err := s.insertFromRC(ctx, userID, k, d, now); err != nil {
				return err
			}
		case sameEntitlement(row.Status, row.ExpiresAt, d, now):
			continue
		default:
			mismatchTotal.Inc()
			log.Warn("entitlement mismatch; fixing from RevenueCat", "product", k.Product, "store", k.Store,
				"ours", row.Status, "revenuecat", d.Status)
			if err := s.fixRow(ctx, userID, row, d, now); err != nil {
				return err
			}
		}
	}
	for k, row := range latest {
		if _, ok := want[k]; !ok && isActive(row.Status, row.ExpiresAt, now) {
			// Never revoke on absence: the id lookup may simply be wrong. Surface it instead.
			mismatchTotal.Inc()
			log.Warn("active entitlement unknown to RevenueCat", "product", k.Product, "store", k.Store)
		}
	}
	return nil
}

func (s *Service) fixRow(ctx context.Context, userID string, row ourRow, d desiredState, now time.Time) error {
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE entitlement
			SET status = $2::entitlement_status, expires_at = $3, trial_ends_at = $4, will_renew = $7,
			    last_event_at = GREATEST(last_event_at, $5), updated_at = now()
			WHERE id = $1::uuid AND last_event_at = $6`,
			row.ID, d.Status, d.ExpiresAt, d.TrialEndsAt, now, row.LastEventAt, d.WillRenew)
		if err != nil {
			return fmt.Errorf("reconcile: fix row: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return nil // a webhook changed it meanwhile; next pass will look again
		}
		return writeOutbox(ctx, tx, rowState{UserID: userID, Product: row.Product, Status: d.Status,
			ExpiresAt: d.ExpiresAt, TrialEndsAt: d.TrialEndsAt, WillRenew: d.WillRenew})
	})
}

func (s *Service) insertFromRC(ctx context.Context, userID string, k prodStore, d desiredState, now time.Time) error {
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			INSERT INTO entitlement (id, user_id, product, status, store, original_transaction_id,
			                         expires_at, last_event_at, trial_ends_at, will_renew, updated_at)
			VALUES (gen_random_uuid(), $1::uuid, $2, $3::entitlement_status, $4::store, $5, $6, $7, $8, $9, now())
			ON CONFLICT (store, original_transaction_id) DO NOTHING`,
			userID, k.Product, d.Status, k.Store, d.SynthTx, d.ExpiresAt, now, d.TrialEndsAt, d.WillRenew)
		if err != nil {
			return fmt.Errorf("reconcile: insert row: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		return writeOutbox(ctx, tx, rowState{UserID: userID, Product: k.Product, Status: d.Status,
			ExpiresAt: d.ExpiresAt, TrialEndsAt: d.TrialEndsAt, WillRenew: d.WillRenew})
	})
}

// upstreamError is a RevenueCat failure; retryable ones (429, 5xx, network) carry RetryAfter.
type upstreamError struct {
	Status     int
	RetryAfter time.Duration
	Err        error
}

func (e *upstreamError) Error() string {
	if e.Status == 0 {
		return fmt.Sprintf("revenuecat: %v", e.Err)
	}
	return fmt.Sprintf("revenuecat: HTTP %d", e.Status)
}

func (e *upstreamError) Unwrap() []error {
	if e.Status == 0 || e.Status == http.StatusTooManyRequests || e.Status >= 500 {
		return []error{errRetryLater, e.Err}
	}
	return []error{e.Err}
}

func (s *Service) fetchSubscriber(ctx context.Context, appUserID string) (subscriberResponse, error) {
	var out subscriberResponse
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		s.cfg.APIBase+"/v1/subscribers/"+url.PathEscape(appUserID), nil)
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+s.cfg.APIKey)
	req.Header.Set("Accept", "application/json")
	res, err := s.cfg.HTTPClient.Do(req)
	if err != nil {
		return out, &upstreamError{Err: err}
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return out, &upstreamError{Err: err}
	}
	switch {
	case res.StatusCode == http.StatusNotFound:
		return out, nil // no purchases
	case res.StatusCode < 200 || res.StatusCode > 299:
		ue := &upstreamError{Status: res.StatusCode}
		if secs, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && secs > 0 {
			ue.RetryAfter = time.Duration(secs) * time.Second
		}
		return out, ue
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return out, fmt.Errorf("revenuecat: decode subscriber: %w", err)
	}
	return out, nil
}

// RunReconcile reconciles every user with recent entitlements once per ReconcileEvery, until ctx
// is done. Only one replica runs a pass at a time (Postgres advisory lock).
func (s *Service) RunReconcile(ctx context.Context) {
	if s.cfg.APIKey == "" {
		s.noKeyOnce.Do(func() { s.log.Warn("REVENUECAT_API_KEY not set; entitlement reconcile disabled") })
		<-ctx.Done()
		return
	}
	// First pass soon after start (jittered) so frequent deploys do not starve it.
	first := min(s.cfg.ReconcileEvery, time.Hour)
	first = first/2 + rand.N(first/2+1)
	t := time.NewTimer(first)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if err := s.reconcilePass(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("entitlement reconcile pass failed", "err", err)
		}
		t.Reset(s.cfg.ReconcileEvery)
	}
}

// reconcilePass walks users with recent entitlement rows in keyset batches.
func (s *Service) reconcilePass(ctx context.Context) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, reconcileLockKey).Scan(&locked); err != nil {
		return err
	}
	if !locked {
		s.log.Info("entitlement reconcile already running elsewhere")
		return nil
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, reconcileLockKey)
	}()

	start := s.now()
	cursor := "00000000-0000-0000-0000-000000000000"
	var users, failed, consecutive int
	for {
		rows, err := s.pool.Query(ctx, `
			SELECT e.user_id::text
			FROM entitlement e JOIN app_user u ON u.id = e.user_id
			WHERE u.deleted_at IS NULL AND e.user_id > $1::uuid
			  AND (e.expires_at IS NULL OR e.expires_at > now() - make_interval(secs => $2))
			GROUP BY e.user_id
			ORDER BY e.user_id
			LIMIT $3`, cursor, reconcileLookback.Seconds(), reconcileBatch)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, id := range ids {
			cursor = id
			users++
			err := s.ReconcileUser(ctx, id)
			var ue *upstreamError
			switch {
			case err == nil:
				consecutive = 0
			case ctx.Err() != nil:
				return ctx.Err()
			default:
				failed++
				consecutive++
				s.log.Warn("entitlement reconcile user failed", "user_id", id, "err", err)
				if consecutive >= reconcileMaxFailures {
					return fmt.Errorf("aborting pass after %d consecutive failures: %w", consecutive, err)
				}
				if errors.As(err, &ue) && ue.RetryAfter > 0 {
					if !sleepCtx(ctx, min(ue.RetryAfter, time.Minute)) {
						return ctx.Err()
					}
				}
			}
			if !sleepCtx(ctx, s.reconcilePace) {
				return ctx.Err()
			}
		}
		if len(ids) < reconcileBatch {
			break
		}
	}
	s.log.Info("entitlement reconcile pass done", "users", users, "failed", failed,
		"latency_ms", s.now().Sub(start).Milliseconds())
	return nil
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

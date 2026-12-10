package entitlements

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

// DB tests run against the local stack when API_TEST_DATABASE_URL is set, e.g.
// postgres://squelch:squelch@localhost:55432/squelch?sslmode=disable

const testSecret = "whsec_test"

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("API_TEST_DATABASE_URL")
	if url == "" || testing.Short() {
		t.Skip("API_TEST_DATABASE_URL not set (or -short)")
	}
	pool, err := pgxpool.New(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func randID(prefix string) string { return prefix + newUUID()[:13] }

// fixture tracks rows a test creates so they can be removed afterwards.
type fixture struct {
	t        *testing.T
	pool     *pgxpool.Pool
	users    []string
	events   []string
	topics   []string
	svc      *Service
	handler  http.Handler
	stubTime time.Time
}

func newFixture(t *testing.T) *fixture {
	pool := testPool(t)
	f := &fixture{t: t, pool: pool, stubTime: time.Now().UTC()}
	f.svc = New(pool, Config{WebhookSecret: testSecret}, nil)
	f.svc.now = func() time.Time { return f.stubTime }
	f.svc.reconcilePace = 0
	f.handler = f.svc.WebhookHandler()
	t.Cleanup(f.cleanup)
	return f
}

func (f *fixture) cleanup() {
	ctx := context.Background()
	for _, q := range []struct {
		sql string
		arg any
	}{
		{`DELETE FROM outbox WHERE key = ANY($1)`, f.users},
		{`DELETE FROM outbox WHERE topic = ANY($1)`, f.topics},
		{`DELETE FROM entitlement WHERE user_id = ANY($1::uuid[])`, f.users},
		{`DELETE FROM app_user WHERE id = ANY($1::uuid[])`, f.users},
		{`DELETE FROM store_event WHERE event_id = ANY($1)`, f.events},
	} {
		if _, err := f.pool.Exec(ctx, q.sql, q.arg); err != nil {
			f.t.Errorf("cleanup %q: %v", q.sql, err)
		}
	}
}

func (f *fixture) user(rcID string) string {
	f.t.Helper()
	id := newUUID()
	var rc *string
	if rcID != "" {
		rc = &rcID
	}
	if _, err := f.pool.Exec(context.Background(),
		`INSERT INTO app_user (id, device_id, market, revenuecat_app_user_id) VALUES ($1, $2, 'US', $3)`,
		id, "test-"+id, rc); err != nil {
		f.t.Fatal(err)
	}
	f.users = append(f.users, id)
	return id
}

func (f *fixture) send(ev map[string]any) int {
	f.t.Helper()
	if id, ok := ev["id"].(string); ok {
		f.events = append(f.events, id)
	}
	b, _ := json.Marshal(map[string]any{"api_version": "1.0", "event": ev})
	r := httptest.NewRequest(http.MethodPost, "/v1/webhooks/revenuecat", strings.NewReader(string(b)))
	r.Header.Set("Authorization", "Bearer "+testSecret)
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w.Code
}

func (f *fixture) mustSend(ev map[string]any) {
	f.t.Helper()
	if code := f.send(ev); code != http.StatusOK {
		f.t.Fatalf("webhook %v: status %d", ev["type"], code)
	}
}

type entRow struct {
	UserID, Product, Status, Store string
	ExpiresAt, TrialEndsAt         *time.Time
	LastEventAt                    time.Time
}

func (f *fixture) row(store, otx string) *entRow {
	f.t.Helper()
	var r entRow
	err := f.pool.QueryRow(context.Background(), `
		SELECT user_id::text, product, status::text, store::text, expires_at, trial_ends_at, last_event_at
		FROM entitlement WHERE store = $1::store AND original_transaction_id = $2`, store, otx).
		Scan(&r.UserID, &r.Product, &r.Status, &r.Store, &r.ExpiresAt, &r.TrialEndsAt, &r.LastEventAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		f.t.Fatal(err)
	}
	return &r
}

func (f *fixture) outbox(userID string) []changePayload {
	f.t.Helper()
	rows, err := f.pool.Query(context.Background(),
		`SELECT topic, payload::text FROM outbox WHERE key = $1 ORDER BY id`, userID)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var out []changePayload
	for rows.Next() {
		var topic, p string
		if err := rows.Scan(&topic, &p); err != nil {
			f.t.Fatal(err)
		}
		if topic != Topic {
			f.t.Fatalf("topic %q", topic)
		}
		var c changePayload
		if err := json.Unmarshal([]byte(p), &c); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

func (f *fixture) storedEvent(id string) bool {
	var n int
	_ = f.pool.QueryRow(context.Background(), `SELECT count(*) FROM store_event WHERE event_id = $1`, id).Scan(&n)
	return n == 1
}

func event(typ, appUser, product, otx string, ts, purchased, expires time.Time, period string) map[string]any {
	ev := map[string]any{
		"id": randID("evt-"), "type": typ, "app_user_id": appUser, "original_app_user_id": appUser,
		"aliases": []string{appUser}, "product_id": product, "period_type": period,
		"purchased_at_ms": purchased.UnixMilli(), "event_timestamp_ms": ts.UnixMilli(),
		"store": "APP_STORE", "environment": "SANDBOX",
		"original_transaction_id": otx, "transaction_id": randID("tx-"),
	}
	if !expires.IsZero() {
		ev["expiration_at_ms"] = expires.UnixMilli()
	}
	return ev
}

// A5: RENEWAL (t=2) arrives before INITIAL_PURCHASE (t=1). The row ends active with the later
// expiry, and resending either event changes nothing.
func TestA5WebhooksOutOfOrder(t *testing.T) {
	f := newFixture(t)
	u := f.user("")
	otx := randID("otx-")
	base := time.Now().UTC().Truncate(time.Millisecond)
	t1, t2 := base.Add(-30*24*time.Hour), base.Add(-time.Hour)
	initial := event("INITIAL_PURCHASE", u, "squelch_annual", otx, t1, t1, t1.Add(7*24*time.Hour), "TRIAL")
	renewal := event("RENEWAL", u, "squelch_annual", otx, t2, t2, t2.Add(365*24*time.Hour), "NORMAL")

	f.mustSend(renewal)
	f.mustSend(initial)

	r := f.row("app_store", otx)
	if r == nil || r.Status != statusActive || r.Product != "annual" || r.UserID != u {
		t.Fatalf("row %+v", r)
	}
	want := t2.Add(365 * 24 * time.Hour)
	if r.ExpiresAt == nil || !r.ExpiresAt.Equal(want) || !r.LastEventAt.Equal(t2) || r.TrialEndsAt != nil {
		t.Fatalf("row %+v, want expiry %v at %v", r, want, t2)
	}
	ob := f.outbox(u)
	if len(ob) != 1 || ob[0].Status != statusActive || ob[0].Product != "annual" || ob[0].SchemaVersion != 1 {
		t.Fatalf("outbox %+v", ob)
	}

	before := testutil.ToFloat64(webhooksTotal.WithLabelValues("RENEWAL", resDuplicate))
	f.mustSend(renewal)
	f.mustSend(initial)
	if got := testutil.ToFloat64(webhooksTotal.WithLabelValues("RENEWAL", resDuplicate)); got != before+1 {
		t.Fatalf("duplicate metric %v -> %v", before, got)
	}
	if r2 := f.row("app_store", otx); *r2.ExpiresAt != *r.ExpiresAt || r2.Status != r.Status || !r2.LastEventAt.Equal(r.LastEventAt) {
		t.Fatalf("resend changed row: %+v", r2)
	}
	if ob := f.outbox(u); len(ob) != 1 {
		t.Fatalf("resend added outbox rows: %+v", ob)
	}
}

func TestDuplicateDeliveryAndUnknownUser(t *testing.T) {
	f := newFixture(t)
	u := f.user("")
	otx := randID("otx-")
	now := time.Now().UTC()
	ev := event("INITIAL_PURCHASE", u, "squelch_monthly", otx, now, now, now.Add(7*24*time.Hour), "TRIAL")
	f.mustSend(ev)
	f.mustSend(ev)
	r := f.row("app_store", otx)
	if r == nil || r.Status != statusTrial || r.TrialEndsAt == nil || r.Product != "monthly" {
		t.Fatalf("row %+v", r)
	}
	if ob := f.outbox(u); len(ob) != 1 || ob[0].TrialEndsAt == nil || ob[0].Status != statusTrial {
		t.Fatalf("outbox %+v", ob)
	}

	ghost := "$RCAnonymousID:" + newUUID()
	otx2 := randID("otx-")
	ev2 := event("INITIAL_PURCHASE", ghost, "squelch_monthly", otx2, now, now, now.Add(time.Hour), "NORMAL")
	f.mustSend(ev2)
	if !f.storedEvent(ev2["id"].(string)) {
		t.Fatal("unknown-user event not stored")
	}
	if f.row("app_store", otx2) != nil {
		t.Fatal("entitlement created for unknown user")
	}

	// Unknown product and store: stored, skipped, 200.
	ev3 := event("RENEWAL", u, "squelch_lifetime", randID("otx-"), now, now, now.Add(time.Hour), "NORMAL")
	f.mustSend(ev3)
	ev4 := event("RENEWAL", u, "squelch_monthly", randID("otx-"), now, now, now.Add(time.Hour), "NORMAL")
	ev4["store"] = "STRIPE"
	f.mustSend(ev4)
	if !f.storedEvent(ev3["id"].(string)) || !f.storedEvent(ev4["id"].(string)) {
		t.Fatal("skipped events not stored")
	}
	if ob := f.outbox(u); len(ob) != 1 {
		t.Fatalf("skipped events wrote outbox: %+v", ob)
	}
}

func TestResolveByRevenueCatID(t *testing.T) {
	f := newFixture(t)
	anon := "$RCAnonymousID:" + newUUID()
	u := f.user(anon)
	otx := randID("otx-")
	now := time.Now().UTC()
	ev := event("INITIAL_PURCHASE", anon, "squelch_annual", otx, now, now, now.Add(time.Hour), "NORMAL")
	f.mustSend(ev)
	if r := f.row("app_store", otx); r == nil || r.UserID != u {
		t.Fatalf("row %+v", r)
	}
}

func TestSubscriberAliasRecordsRevenueCatID(t *testing.T) {
	f := newFixture(t)
	u := f.user("")
	anon := "$RCAnonymousID:" + newUUID()
	f.mustSend(map[string]any{
		"id": randID("evt-"), "type": "SUBSCRIBER_ALIAS", "app_user_id": u, "original_app_user_id": anon,
		"aliases": []string{anon, u}, "event_timestamp_ms": time.Now().UnixMilli(),
	})
	var rc *string
	if err := f.pool.QueryRow(context.Background(), `SELECT revenuecat_app_user_id FROM app_user WHERE id = $1`, u).Scan(&rc); err != nil {
		t.Fatal(err)
	}
	if rc == nil || *rc != anon {
		t.Fatalf("revenuecat_app_user_id = %v", rc)
	}
}

func TestRefundAndCancellation(t *testing.T) {
	f := newFixture(t)
	u := f.user("")
	otx := randID("otx-")
	now := time.Now().UTC().Truncate(time.Millisecond)
	exp := now.Add(30 * 24 * time.Hour)
	f.mustSend(event("INITIAL_PURCHASE", u, "squelch_monthly", otx, now.Add(-3*time.Hour), now.Add(-3*time.Hour), exp, "NORMAL"))

	cancel := event("CANCELLATION", u, "squelch_monthly", otx, now.Add(-2*time.Hour), now.Add(-3*time.Hour), exp, "NORMAL")
	cancel["cancel_reason"] = "UNSUBSCRIBE"
	f.mustSend(cancel)
	if r := f.row("app_store", otx); r.Status != statusActive || !r.ExpiresAt.Equal(exp) {
		t.Fatalf("auto-renew off should keep access: %+v", r)
	}
	// Auto-renew off is a change the notifier needs: it cancels the day-5 trial reminder.
	if ob := f.outbox(u); len(ob) != 2 || !ob[0].WillRenew || ob[1].WillRenew || ob[1].Status != statusActive {
		t.Fatalf("cancellation outbox: %+v", ob)
	}
	f.mustSend(cancel) // duplicate delivery: no new message
	if ob := f.outbox(u); len(ob) != 2 {
		t.Fatalf("duplicate cancellation wrote outbox: %+v", ob)
	}

	refund := event("CANCELLATION", u, "squelch_monthly", otx, now.Add(-time.Hour), now.Add(-3*time.Hour), now.Add(-time.Hour), "NORMAL")
	refund["cancel_reason"] = "CUSTOMER_SUPPORT"
	f.mustSend(refund)
	if r := f.row("app_store", otx); r.Status != statusRefunded {
		t.Fatalf("refund: %+v", r)
	}
	ob := f.outbox(u)
	if len(ob) != 3 || ob[2].Status != statusRefunded || ob[2].WillRenew {
		t.Fatalf("outbox %+v", ob)
	}
}

func TestFlightPass(t *testing.T) {
	f := newFixture(t)
	u := f.user("")
	tx := randID("tx-")
	purchased := time.Now().UTC().Truncate(time.Millisecond).Add(-time.Hour)
	ev := event("NON_RENEWING_PURCHASE", u, "squelch_flight_pass", "", purchased, purchased, time.Time{}, "NORMAL")
	ev["transaction_id"] = tx
	delete(ev, "original_transaction_id")
	ev["store"] = "PLAY_STORE"
	f.mustSend(ev)
	r := f.row("play_store", tx)
	if r == nil || r.Product != "flight_pass" || r.Status != statusActive || !r.ExpiresAt.Equal(purchased.Add(24*time.Hour)) {
		t.Fatalf("row %+v", r)
	}
	ob := f.outbox(u)
	if len(ob) != 1 || ob[0].ExpiresAt == nil || ob[0].Product != "flight_pass" {
		t.Fatalf("outbox %+v", ob)
	}
}

func TestTransferMovesEntitlements(t *testing.T) {
	f := newFixture(t)
	from, to := f.user(""), f.user("")
	otx := randID("otx-")
	now := time.Now().UTC().Truncate(time.Millisecond)
	f.mustSend(event("INITIAL_PURCHASE", from, "squelch_annual", otx, now.Add(-time.Hour), now.Add(-time.Hour), now.Add(time.Hour), "NORMAL"))
	f.mustSend(map[string]any{
		"id": randID("evt-"), "type": "TRANSFER", "transferred_from": []string{from}, "transferred_to": []string{to},
		"store": "APP_STORE", "event_timestamp_ms": now.UnixMilli(),
	})
	if r := f.row("app_store", otx); r.UserID != to {
		t.Fatalf("row %+v", r)
	}
	if ob := f.outbox(to); len(ob) != 1 || ob[0].UserID != to {
		t.Fatalf("outbox %+v", ob)
	}
}

// fakeRC serves GET /v1/subscribers/{id} from a map.
func fakeRC(t *testing.T, subs map[string]string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk_test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/v1/subscribers/")
		body, ok := subs[id]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestReconcileUser(t *testing.T) {
	f := newFixture(t)
	u := f.user("")
	otx := randID("otx-")
	now := time.Now().UTC().Truncate(time.Second)
	// Our row: monthly that we think lapsed (missed RENEWAL webhook).
	f.mustSend(event("INITIAL_PURCHASE", u, "squelch_monthly", otx, now.Add(-31*24*time.Hour), now.Add(-31*24*time.Hour), now.Add(-24*time.Hour), "NORMAL"))
	// And an active annual on Play that RevenueCat does not know about: must not be revoked.
	otxPlay := randID("otx-")
	evPlay := event("INITIAL_PURCHASE", u, "squelch_annual", otxPlay, now.Add(-time.Hour), now.Add(-time.Hour), now.Add(300*24*time.Hour), "NORMAL")
	evPlay["store"] = "PLAY_STORE"
	f.mustSend(evPlay)

	renewed := now.Add(29 * 24 * time.Hour)
	passAt := now.Add(-2 * time.Hour)
	body := fmt.Sprintf(`{"subscriber":{"subscriptions":{
		"squelch_monthly":{"expires_date":%q,"original_purchase_date":%q,"period_type":"normal","store":"app_store"}},
		"non_subscriptions":{"squelch_flight_pass":[{"id":"np1","purchase_date":%q,"store":"app_store"}]}}}`,
		renewed.Format(time.RFC3339), now.Add(-31*24*time.Hour).Format(time.RFC3339), passAt.Format(time.RFC3339))
	srv := fakeRC(t, map[string]string{u: body})
	f.svc.cfg.APIKey = "sk_test"
	f.svc.cfg.APIBase = srv.URL

	before := testutil.ToFloat64(mismatchTotal)
	if err := f.svc.ReconcileUser(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	// monthly fixed + flight pass created + play annual unknown upstream = 3.
	if got := testutil.ToFloat64(mismatchTotal) - before; got != 3 {
		t.Fatalf("mismatches %v, want 3", got)
	}
	r := f.row("app_store", otx)
	if r.Status != statusActive || !r.ExpiresAt.Equal(renewed) || !r.LastEventAt.After(now.Add(-time.Minute)) {
		t.Fatalf("monthly not fixed: %+v", r)
	}
	if p := f.row("play_store", otxPlay); p.Status != statusActive {
		t.Fatalf("play annual revoked: %+v", p)
	}
	pass := f.row("app_store", "rc:squelch_flight_pass:np1")
	if pass == nil || pass.Status != statusActive || !pass.ExpiresAt.Equal(passAt.Add(24*time.Hour)) {
		t.Fatalf("flight pass not created: %+v", pass)
	}
	ob := f.outbox(u)
	if len(ob) != 4 { // 2 webhooks + fix + create
		t.Fatalf("outbox %+v", ob)
	}

	// Second run: nothing left to fix except the upstream-unknown row.
	before = testutil.ToFloat64(mismatchTotal)
	if err := f.svc.ReconcileUser(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	if got := testutil.ToFloat64(mismatchTotal) - before; got != 1 {
		t.Fatalf("second run mismatches %v, want 1", got)
	}
	if ob := f.outbox(u); len(ob) != 4 {
		t.Fatalf("second run wrote outbox: %d", len(ob))
	}

	// A real webhook for the pass supersedes the synthetic row.
	realPass := event("NON_RENEWING_PURCHASE", u, "squelch_flight_pass", randID("tx-"), now, passAt, time.Time{}, "NORMAL")
	f.mustSend(realPass)
	if f.row("app_store", "rc:squelch_flight_pass:np1") != nil {
		t.Fatal("synthetic row kept after real webhook")
	}

	// RevenueCat 404 (unknown subscriber) is not an error and revokes nothing.
	u2 := f.user("")
	if err := f.svc.ReconcileUser(context.Background(), u2); err != nil {
		t.Fatal(err)
	}
}

func TestReconcilePassWalksUsers(t *testing.T) {
	f := newFixture(t)
	u := f.user("$RCAnonymousID:" + newUUID())
	otx := randID("otx-")
	now := time.Now().UTC().Truncate(time.Second)
	anon := ""
	_ = f.pool.QueryRow(context.Background(), `SELECT revenuecat_app_user_id FROM app_user WHERE id=$1`, u).Scan(&anon)
	f.mustSend(event("INITIAL_PURCHASE", anon, "squelch_monthly", otx, now.Add(-time.Hour), now.Add(-time.Hour), now.Add(time.Hour), "NORMAL"))
	refunded := now.Add(-time.Minute)
	body := fmt.Sprintf(`{"subscriber":{"subscriptions":{"squelch_monthly":{"expires_date":%q,"period_type":"normal","store":"app_store","refunded_at":%q}}}}`,
		now.Add(time.Hour).Format(time.RFC3339), refunded.Format(time.RFC3339))
	srv := fakeRC(t, map[string]string{anon: body})
	f.svc.cfg.APIKey = "sk_test"
	f.svc.cfg.APIBase = srv.URL
	if err := f.svc.reconcilePass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r := f.row("app_store", otx); r.Status != statusRefunded {
		t.Fatalf("pass did not reconcile user (looked up by revenuecat id): %+v", r)
	}
}

type fakeProducer struct {
	mu      sync.Mutex
	got     []string
	failOn  string
	failsN  int
	failErr error
}

func (p *fakeProducer) Produce(_ context.Context, topic, key string, value []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	var m map[string]any
	_ = json.Unmarshal(value, &m)
	n, _ := m["n"].(string)
	if n == p.failOn && p.failsN > 0 {
		p.failsN--
		return p.failErr
	}
	p.got = append(p.got, n)
	return nil
}

func (p *fakeProducer) seen() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.got...)
}

func TestRunOutbox(t *testing.T) {
	f := newFixture(t)
	topic := "test.outbox." + newUUID()
	f.topics = append(f.topics, topic)
	ctx := context.Background()
	for _, n := range []string{"1", "2", "3"} {
		if _, err := f.pool.Exec(ctx, `INSERT INTO outbox (topic, key, payload) VALUES ($1, 'k', $2::jsonb)`,
			topic, fmt.Sprintf(`{"n":%q}`, n)); err != nil {
			t.Fatal(err)
		}
	}
	p := &fakeProducer{failOn: "2", failsN: 2, failErr: errors.New("broker down")}
	before := testutil.ToFloat64(outboxErrorsTotal)
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		runOutbox(runCtx, f.pool, p, nil, outboxOpts{
			poll: 10 * time.Millisecond, minBackoff: 5 * time.Millisecond, maxBackoff: 20 * time.Millisecond,
			lockKey: outboxLockKey + 1000, topics: []string{topic},
		})
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for len(p.seen()) < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done

	if got := p.seen(); strings.Join(got, ",") != "1,2,3" {
		t.Fatalf("produced %v, want 1,2,3 in order with no repeats", got)
	}
	if got := testutil.ToFloat64(outboxErrorsTotal) - before; got != 2 {
		t.Fatalf("errors %v, want 2", got)
	}
	var unsent int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE topic = $1 AND sent_at IS NULL`, topic).Scan(&unsent); err != nil {
		t.Fatal(err)
	}
	if unsent != 0 {
		t.Fatalf("%d rows left unsent", unsent)
	}
}

package httpapi

// WP10/WP11 integration tests (admin review, legal status, kill switch, flags, alerts, home
// feed, follow). Same database as integration_test.go: API_TEST_DATABASE_URL.

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/packages/edgekit/urlsign"
	"github.com/squelch/squelch/services/api/internal/auth"
	"github.com/squelch/squelch/services/api/internal/follow"
	"github.com/squelch/squelch/services/api/internal/ratelimit"
	"github.com/squelch/squelch/services/api/internal/store"
)

const (
	testAdminToken = "dev-admin-token-for-integration-tests-0123456789"
	sfoTowerFeed   = "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b"
)

type fakeFollow struct {
	mu      sync.Mutex
	touched []string
}

func (f *fakeFollow) Current(_ context.Context, icao string) (*contracts.FollowState, error) {
	id := uuid.MustParse(sfoTowerFeed)
	return &contracts.FollowState{Icao24: icao, State: "tuned", FeedId: &id}, nil
}

func (f *fakeFollow) Touch(_ context.Context, icao ...string) {
	f.mu.Lock()
	f.touched = append(f.touched, icao...)
	f.mu.Unlock()
}

type clockVar struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clockVar) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clockVar) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type wp10Env struct {
	*env
	clock *clockVar
}

func newWP10Env(t *testing.T) *wp10Env {
	dsn := os.Getenv("API_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("API_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pg, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	sig, _ := urlsign.New(urlKey, "")
	clk := &clockVar{t: time.Now()}
	s := New(Deps{
		Store: pg, Tokens: auth.NewTokens(strings.Repeat("j", 32), "", 15*time.Minute), Identity: auth.NewVerifier(),
		Limiter: ratelimit.New(rdb, time.Minute), Signer: sig, RelayURL: relayURL,
		RefreshTTL: time.Hour, CountryHeader: "CF-IPCountry", RateLimit: 10_000, SessionLimit: 10_000,
		Admin: auth.NewAdminVerifier(auth.AdminConfig{DevToken: testAdminToken}), Redis: rdb,
		Follow: &fakeFollow{}, FreeFollow: follow.FreeGate{RDB: rdb, For: FollowFreeSeconds * time.Second, Now: clk.now},
		HomeCacheTTL: time.Millisecond,
	})
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return &wp10Env{env: &env{t: t, pg: pg, srv: srv, sig: sig}, clock: clk}
}

func (e *wp10Env) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pg.Pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		e.t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func (e *wp10Env) hasColumn(table, col string) bool {
	return e.count(`SELECT count(*)::int FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = $1 AND column_name = $2`, table, col) > 0
}

// insertCandidate adds a high-severity candidate awaiting review (cleanup removes it).
func (e *wp10Env) insertCandidate(title string) string {
	id := uuid.NewString()
	e.exec(`INSERT INTO event (id, type, severity, dedupe_key, status, title, feed_id, airport_icao, detected_at)
		VALUES ($1, 'mayday', 'high', $2, 'candidate', $3, $4, 'KSFO', now())`, id, "test:"+id, title, sfoTowerFeed)
	if e.hasColumn("event", "review_requested_at") { // migration 0008 (event worker)
		e.exec(`UPDATE event SET review_requested_at = now() WHERE id = $1`, id)
	}
	e.t.Cleanup(func() {
		ctx := context.Background()
		for _, q := range []string{`DELETE FROM outbox WHERE key = $1`, `DELETE FROM review_decision WHERE event_id = $1::uuid`,
			`DELETE FROM audit_log WHERE target = 'event:' || $1`, `DELETE FROM event WHERE id = $1::uuid`} {
			_, _ = e.pg.Pool.Exec(ctx, q, id)
		}
	})
	return id
}

// Acceptance mayday_bird_strike (API side): approval publishes exactly once, with one outbox
// row, one decision, an audit entry, and the card leads the home feed.
func TestReviewApprovePublishesOnce(t *testing.T) {
	e := newWP10Env(t)
	id := e.insertCandidate("Mayday: bird strike on departure")

	res, b := e.do("GET", "/v1/admin/review?limit=200", testAdminToken, nil)
	if res.StatusCode != 200 || !strings.Contains(string(b), id) {
		t.Fatalf("queue: %d %s", res.StatusCode, b)
	}
	if res, b := e.do("POST", "/v1/admin/review/"+id, testAdminToken, map[string]any{"decision": "maybe"}); res.StatusCode != 400 {
		t.Fatalf("bad decision: %d %s", res.StatusCode, b)
	}
	if res, b := e.do("POST", "/v1/admin/review/"+id, testAdminToken, map[string]any{"decision": "confirm", "note": "heard it"}); res.StatusCode != 204 {
		t.Fatalf("approve: %d %s", res.StatusCode, b)
	}
	if res, _ := e.do("POST", "/v1/admin/review/"+id, testAdminToken, map[string]any{"decision": "confirm"}); res.StatusCode != 409 {
		t.Fatalf("second approve must conflict: %d", res.StatusCode)
	}
	if n := e.count(`SELECT count(*)::int FROM outbox WHERE topic = 'events.confirmed' AND key = $1 AND payload->>'status' = 'published'`, id); n != 1 {
		t.Fatalf("outbox rows: %d", n)
	}
	if n := e.count(`SELECT count(*)::int FROM review_decision WHERE event_id = $1 AND decision = 'confirm'`, id); n != 1 {
		t.Fatalf("decisions: %d", n)
	}
	if n := e.count(`SELECT count(*)::int FROM audit_log WHERE target = 'event:' || $1 AND action = 'event.review'`, id); n != 1 {
		t.Fatalf("audit: %d", n)
	}
	if n := e.count(`SELECT count(*)::int FROM event WHERE id = $1 AND status = 'published' AND reviewed_by IS NOT NULL AND published_at IS NOT NULL`, id); n != 1 {
		t.Fatal("event not published with reviewer")
	}

	u := e.newUser("USA")
	for i := 0; i < 3; i++ { // one view per user per day
		if res, b := e.do("GET", "/v1/events/"+id, u.AccessToken, nil); res.StatusCode != 200 {
			t.Fatalf("event: %d %s", res.StatusCode, b)
		}
	}
	if n := e.count(`SELECT view_count::int FROM event WHERE id = $1`, id); n != 1 {
		t.Fatalf("views: %d", n)
	}
	res, b = e.do("GET", "/v1/feed/home?near=37.62,-122.38", u.AccessToken, nil)
	if res.StatusCode != 200 {
		t.Fatalf("home: %d %s", res.StatusCode, b)
	}
	var home contracts.HomeFeed
	_ = json.Unmarshal(b, &home)
	if home.Sections == nil || len(*home.Sections) == 0 {
		t.Fatalf("home sections: %s", b)
	}
	first := (*home.Sections)[0]
	if first.Id == nil || *first.Id != contracts.HomeFeedSectionsIdHappeningNow || first.Cards == nil || len(*first.Cards) == 0 ||
		(*first.Cards)[0].Id.String() != id {
		t.Fatalf("mayday card must lead the home feed: %s", b)
	}
}

func TestReviewReject(t *testing.T) {
	e := newWP10Env(t)
	id := e.insertCandidate("Possible emergency")
	if res, b := e.do("POST", "/v1/admin/review/"+id, testAdminToken, map[string]any{"decision": "reject"}); res.StatusCode != 204 {
		t.Fatalf("reject: %d %s", res.StatusCode, b)
	}
	if n := e.count(`SELECT count(*)::int FROM outbox WHERE key = $1`, id); n != 0 {
		t.Fatal("rejected event must not be published")
	}
	u := e.newUser("USA")
	if res, _ := e.do("GET", "/v1/events/"+id, u.AccessToken, nil); res.StatusCode != 404 {
		t.Fatalf("rejected event visible: %d", res.StatusCode)
	}
	if res, _ := e.do("POST", "/v1/admin/review/"+uuid.NewString(), testAdminToken, map[string]any{"decision": "reject"}); res.StatusCode != 404 {
		t.Fatalf("unknown event: %d", res.StatusCode)
	}
}

// Canada needs a sign-off; UK and India feeds cannot exist at all.
func TestLegalStatusRules(t *testing.T) {
	e := newWP10Env(t)
	t.Cleanup(func() {
		e.exec(`UPDATE feed SET legal_status = 'pending_legal', legal_signoff_ref = NULL, kill_reason = NULL WHERE id = $1`, yyzTower)
		e.exec(`DELETE FROM audit_log WHERE target = 'feed:' || $1`, yyzTower)
	})
	path := "/v1/admin/feeds/" + yyzTower + "/legal-status"
	if res, b := e.do("PUT", path, testAdminToken, map[string]any{"legal_status": "live"}); res.StatusCode != 422 {
		t.Fatalf("CA live without sign-off: %d %s", res.StatusCode, b)
	}
	if res, b := e.do("PUT", path, testAdminToken, map[string]any{"legal_status": "disabled"}); res.StatusCode != 422 {
		t.Fatalf("disable without reason: %d %s", res.StatusCode, b)
	}
	if res, b := e.do("PUT", path, testAdminToken, map[string]any{"legal_status": "live", "legal_signoff_ref": "COUNSEL-2026-014"}); res.StatusCode != 204 {
		t.Fatalf("CA live with sign-off: %d %s", res.StatusCode, b)
	}
	if n := e.count(`SELECT count(*)::int FROM audit_log WHERE target = 'feed:' || $1 AND action = 'feed.legal_status'`, yyzTower); n != 1 {
		t.Fatalf("audit rows: %d", n)
	}
	if res, _ := e.do("PUT", "/v1/admin/feeds/"+uuid.NewString()+"/legal-status", testAdminToken, map[string]any{"legal_status": "live"}); res.StatusCode != 404 {
		t.Fatalf("unknown feed: %d", res.StatusCode)
	}
	// The schema refuses a UK or Indian feed outright (there is nothing for the endpoint to flip).
	for _, m := range []string{"UK", "IN"} {
		_, err := e.pg.Pool.Exec(context.Background(), `INSERT INTO feed (id, facility_id, kind, label, frequency_khz, market, legal_status)
			VALUES ($1, $2, 'tower', 'Forbidden', 118500, $3, 'pending_legal')`, uuid.NewString(), sfoFacil, m)
		if err == nil {
			t.Fatalf("%s feed was created", m)
		}
	}
}

func TestKillSwitchStopsPlayback(t *testing.T) {
	e := newWP10Env(t)
	f := e.tempFeed("live", "live")
	t.Cleanup(func() { e.exec(`DELETE FROM audit_log WHERE target = 'feed:' || $1 OR target = $1`, f) })
	u := e.newUser("USA")
	if code, _ := e.stream(u.AccessToken, f); code != 200 {
		t.Fatalf("before: %d", code)
	}
	res, b := e.do("POST", "/v1/admin/kill-switch", testAdminToken, map[string]any{"scope": "feed", "target": f, "reason": "receiver picked up a private frequency"})
	if res.StatusCode != 200 || !strings.Contains(string(b), f) {
		t.Fatalf("kill: %d %s", res.StatusCode, b)
	}
	if code, g := e.stream(u.AccessToken, f); code != 403 || g["code"] != "feed_disabled" {
		t.Fatalf("after: %d %v", code, g)
	}
	if res, _ := e.do("POST", "/v1/admin/kill-switch", testAdminToken, map[string]any{"scope": "market", "target": "UK", "reason": "x"}); res.StatusCode != 404 {
		t.Fatalf("UK market has no feeds: %d", res.StatusCode)
	}
	if res, _ := e.do("POST", "/v1/admin/kill-switch", testAdminToken, map[string]any{"scope": "feed", "target": f}); res.StatusCode != 400 {
		t.Fatalf("reason required: %d", res.StatusCode)
	}
}

func TestAdminFlags(t *testing.T) {
	e := newWP10Env(t)
	t.Cleanup(func() {
		e.exec(`DELETE FROM flag WHERE key = 'test.wp10'`)
		e.exec(`DELETE FROM audit_log WHERE target = 'flag:test.wp10'`)
	})
	if res, b := e.do("PUT", "/v1/admin/flags/test.wp10", testAdminToken, map[string]any{"value": map[string]int{"a": 1}}); res.StatusCode != 204 {
		t.Fatalf("set: %d %s", res.StatusCode, b)
	}
	res, b := e.do("GET", "/v1/admin/flags", testAdminToken, nil)
	if res.StatusCode != 200 || !strings.Contains(string(b), `"test.wp10"`) {
		t.Fatalf("list: %d %s", res.StatusCode, b)
	}
	if res, _ := e.do("PUT", "/v1/admin/flags/Bad-Key", testAdminToken, map[string]any{"value": 1}); res.StatusCode != 400 {
		t.Fatalf("bad key: %d", res.StatusCode)
	}
	res, b = e.do("GET", "/v1/admin/feeds", testAdminToken, nil)
	if res.StatusCode != 200 || !strings.Contains(string(b), yyzTower) || strings.Contains(string(b), `"market":"UK"`) {
		t.Fatalf("feeds: %d %s", res.StatusCode, b)
	}
}

func TestAlertsFreeRuleAndPushToken(t *testing.T) {
	e := newWP10Env(t)
	u := e.newUser("USA")
	t.Cleanup(func() {
		e.exec(`DELETE FROM alert_subscription WHERE user_id = $1`, u.User.ID)
		e.exec(`DELETE FROM push_token WHERE user_id = $1`, u.User.ID)
		e.exec(`DELETE FROM alert_preference WHERE user_id = $1`, u.User.ID)
	})
	two := map[string]any{"subscriptions": []map[string]any{
		{"scope_kind": "airport", "scope_value": "KSFO", "min_severity": "high"},
		{"scope_kind": "airport", "scope_value": "KJFK", "min_severity": "high"}}}
	if res, b := e.do("PUT", "/v1/alerts", u.AccessToken, two); res.StatusCode != 402 {
		t.Fatalf("free two airports: %d %s", res.StatusCode, b)
	}
	one := map[string]any{"subscriptions": []map[string]any{{"scope_kind": "airport", "scope_value": "ksfo", "min_severity": "high"}},
		"daily_cap": 3, "quiet_hours": map[string]string{"start": "22:00", "end": "07:00", "tz": "America/Los_Angeles"}}
	if res, b := e.do("PUT", "/v1/alerts", u.AccessToken, one); res.StatusCode != 204 {
		t.Fatalf("free one airport: %d %s", res.StatusCode, b)
	}
	res, b := e.do("GET", "/v1/alerts", u.AccessToken, nil)
	if res.StatusCode != 200 || !strings.Contains(string(b), `"KSFO"`) || !strings.Contains(string(b), `"daily_cap":3`) || !strings.Contains(string(b), "22:00") {
		t.Fatalf("get: %d %s", res.StatusCode, b)
	}
	if res, _ := e.do("PUT", "/v1/alerts", u.AccessToken, map[string]any{"quiet_hours": map[string]string{"start": "25:00", "end": "07:00"}}); res.StatusCode != 400 {
		t.Fatalf("bad quiet hours: %d", res.StatusCode)
	}
	if res, _ := e.do("PUT", "/v1/alerts", u.AccessToken, map[string]any{"quiet_hours": nil}); res.StatusCode != 204 {
		t.Fatalf("clear quiet hours: %d", res.StatusCode)
	}
	if _, b := e.do("GET", "/v1/alerts", u.AccessToken, nil); !strings.Contains(string(b), `"quiet_hours":null`) {
		t.Fatalf("quiet hours not cleared: %s", b)
	}
	if res, b := e.do("POST", "/v1/devices/push-token", u.AccessToken, map[string]string{"token": "abc123", "platform": "ios"}); res.StatusCode != 204 {
		t.Fatalf("push token: %d %s", res.StatusCode, b)
	}
	if res, _ := e.do("POST", "/v1/devices/push-token", u.AccessToken, map[string]string{"token": "abc123", "platform": "apns"}); res.StatusCode != 400 {
		t.Fatalf("platform apns: %d", res.StatusCode)
	}
}

func TestFollowTiers(t *testing.T) {
	e := newWP10Env(t)
	free := e.newUser("USA")
	if res, b := e.do("GET", "/v1/aircraft/a4c2f1/follow", free.AccessToken, nil); res.StatusCode != 200 || !strings.Contains(string(b), `"tuned"`) {
		t.Fatalf("free first two minutes: %d %s", res.StatusCode, b)
	}
	e.clock.add(FollowFreeSeconds*time.Second + time.Second)
	res, b := e.do("GET", "/v1/aircraft/a4c2f1/follow", free.AccessToken, nil)
	if res.StatusCode != 402 || !strings.Contains(string(b), "upgrade_context") {
		t.Fatalf("free after allowance: %d %s", res.StatusCode, b)
	}
	if res, _ := e.do("GET", "/v1/aircraft/a81c3e/follow", free.AccessToken, nil); res.StatusCode != 404 {
		t.Fatalf("blocked aircraft must look unknown: %d", res.StatusCode)
	}
	if res, _ := e.do("GET", "/v1/aircraft/a4c2f1/log", free.AccessToken, nil); res.StatusCode != 402 {
		t.Fatalf("free log: %d", res.StatusCode)
	}
	prem := e.newUser("USA")
	e.grant(prem.User.ID, "monthly", time.Now().Add(24*time.Hour))
	if res, b := e.do("GET", "/v1/aircraft/a4c2f1/follow", prem.AccessToken, nil); res.StatusCode != 200 {
		t.Fatalf("premium follow: %d %s", res.StatusCode, b)
	}
	if res, b := e.do("GET", "/v1/aircraft/a4c2f1/log", prem.AccessToken, nil); res.StatusCode != 200 || !strings.Contains(string(b), `"transmissions"`) {
		t.Fatalf("premium log: %d %s", res.StatusCode, b)
	}
	old := time.Now().Add(-3 * 24 * time.Hour).UTC().Format(time.RFC3339)
	if res, _ := e.do("GET", "/v1/aircraft/a4c2f1/log?since="+old, prem.AccessToken, nil); res.StatusCode != 402 {
		t.Fatalf("monthly log older than 24 h: %d", res.StatusCode)
	}
}

func TestHomeFeedEditions(t *testing.T) {
	e := newWP10Env(t)
	u := e.newUser("GBR")
	res, b := e.do("GET", "/v1/feed/home", u.AccessToken, nil)
	if res.StatusCode != 200 {
		t.Fatalf("home: %d %s", res.StatusCode, b)
	}
	var home contracts.HomeFeed
	_ = json.Unmarshal(b, &home)
	if home.Sections == nil || len(*home.Sections) == 0 || *(*home.Sections)[0].Id != contracts.HomeFeedSectionsIdLiveTraffic {
		t.Fatalf("UK edition leads with live traffic: %s", b)
	}
	for _, a := range *(*home.Sections)[0].Airports {
		if a.HasAudio != nil && *a.HasAudio {
			t.Fatalf("UK airport with audio: %s", *a.Icao)
		}
	}
	if res, _ := e.do("GET", "/v1/feed/home?edition=FR", u.AccessToken, nil); res.StatusCode != 400 {
		t.Fatalf("unknown edition: %d", res.StatusCode)
	}
	if res, _ := e.do("GET", "/v1/feed/home?near=abc", u.AccessToken, nil); res.StatusCode != 400 {
		t.Fatalf("bad near: %d", res.StatusCode)
	}
}

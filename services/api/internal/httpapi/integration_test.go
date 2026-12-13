package httpapi

// Integration tests against a migrated, seeded Postgres (make dev or make migrate seed).
// Run with API_TEST_DATABASE_URL=postgres://squelch:squelch@localhost:55432/squelch?sslmode=disable.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/squelch/squelch/packages/edgekit/urlsign"
	"github.com/squelch/squelch/services/api/internal/auth"
	"github.com/squelch/squelch/services/api/internal/ratelimit"
	"github.com/squelch/squelch/services/api/internal/store"
)

const (
	jfkTower = "30000000-0000-7000-8000-000000000006"
	yyzTower = "30000000-0000-7000-8000-000000000010" // pending_legal
	sfoFacil = "10000000-0000-7000-8000-000000000001"
	relayURL = "http://relay.test"
	urlKey   = "0123456789abcdef0123456789abcdef"
)

type env struct {
	t   *testing.T
	pg  *store.PG
	srv *httptest.Server
	sig *urlsign.Signer
}

func newEnv(t *testing.T) *env {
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
	sig, err := urlsign.New(urlKey, "")
	if err != nil {
		t.Fatal(err)
	}
	s := New(Deps{
		Store: pg, Tokens: auth.NewTokens(strings.Repeat("j", 32), "", 15*time.Minute), Identity: auth.NewVerifier(),
		Limiter: ratelimit.New(redis.NewClient(&redis.Options{Addr: mr.Addr()}), time.Minute), Signer: sig, RelayURL: relayURL,
		RefreshTTL: time.Hour, CountryHeader: "CF-IPCountry", RateLimit: 10_000, SessionLimit: 10_000,
	})
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return &env{t: t, pg: pg, srv: srv, sig: sig}
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pg.Pool.Exec(context.Background(), sql, args...); err != nil {
		e.t.Fatalf("%s: %v", sql, err)
	}
}

type session struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	User         struct {
		ID      string `json:"id"`
		Tier    string `json:"tier"`
		Market  string `json:"market"`
		Edition string `json:"edition"`
		Product string `json:"product"`
	} `json:"user"`
}

func (e *env) do(method, path, token string, body any, hdr ...string) (*http.Response, []byte) {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, rd)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, b
}

// newUser creates a device session; cleanup deletes the user and its rows.
func (e *env) newUser(storefront string, hdr ...string) session {
	e.t.Helper()
	dev := "test-" + uuid.NewString()
	res, b := e.do("POST", "/v1/session", "", map[string]any{"device_id": dev, "storefront": storefront, "platform": "ios", "app_version": "1.0.0"}, hdr...)
	if res.StatusCode != 200 {
		e.t.Fatalf("session: %d %s", res.StatusCode, b)
	}
	var s session
	if err := json.Unmarshal(b, &s); err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() {
		ctx := context.Background()
		for _, q := range []string{`DELETE FROM usage_counter WHERE user_id = $1`, `DELETE FROM entitlement WHERE user_id = $1`, `DELETE FROM app_user WHERE id = $1`} {
			_, _ = e.pg.Pool.Exec(ctx, q, s.User.ID)
		}
	})
	return s
}

func (e *env) grant(userID, product string, expires time.Time) {
	e.exec(`INSERT INTO entitlement (id, user_id, product, status, store, original_transaction_id, expires_at, last_event_at)
		VALUES ($1, $2, $3, 'active', 'app_store', $4, $5, now())`, uuid.NewString(), userID, product, "tx-"+uuid.NewString(), expires)
}

func (e *env) stream(token, feed string) (int, map[string]any) {
	res, b := e.do("GET", "/v1/feeds/"+feed+"/stream", token, nil)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return res.StatusCode, m
}

// tempFeed adds a feed at SFO (removed on cleanup).
func (e *env) tempFeed(legal, state string) string {
	id := uuid.NewString()
	var reason any
	if legal == "disabled" {
		reason = "integration test"
	}
	e.exec(`INSERT INTO feed (id, facility_id, kind, label, frequency_khz, market, legal_status, kill_reason)
		VALUES ($1, $2, 'tower', 'Test Feed', 127000, 'US', $3, $4)`, id, sfoFacil, legal, reason)
	e.exec(`INSERT INTO feed_status (feed_id, state, last_packet_at) VALUES ($1, $2, now())`, id, state)
	e.t.Cleanup(func() {
		ctx := context.Background()
		_, _ = e.pg.Pool.Exec(ctx, `DELETE FROM transmission WHERE feed_id = $1`, id)
		_, _ = e.pg.Pool.Exec(ctx, `DELETE FROM feed_status WHERE feed_id = $1`, id)
		_, _ = e.pg.Pool.Exec(ctx, `DELETE FROM feed WHERE id = $1`, id)
	})
	return id
}

func (e *env) history(token, feed string, from, to time.Time) (int, map[string]any) {
	q := url.Values{"from": {from.UTC().Format(time.RFC3339)}, "to": {to.UTC().Format(time.RFC3339)}}
	res, b := e.do("GET", "/v1/feeds/"+feed+"/history?"+q.Encode(), token, nil)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return res.StatusCode, m
}

// A1/A3 + the paywall rule: a free token never receives an rt URL except for its home feed.
func TestFreeNeverGetsRealtimeExceptHome(t *testing.T) {
	e := newEnv(t)
	homeF, otherF, farF := e.tempFeed("live", "live"), e.tempFeed("live", "live"), e.tempFeed("live", "live")
	u := e.newUser("USA")
	if u.User.Tier != "free" || u.User.Market != "US" {
		t.Fatalf("session: %+v", u.User)
	}
	for _, f := range []string{homeF, otherF, farF} {
		code, g := e.stream(u.AccessToken, f)
		if code != 200 || g["rendition"] != "d60" || g["delay_seconds"] != float64(60) {
			t.Fatalf("free %s: %d %v", f, code, g)
		}
		path := strings.TrimPrefix(g["url"].(string), relayURL)
		if !strings.Contains(path, "/d60/") || !strings.HasSuffix(path, "/master.m3u8") {
			t.Fatalf("url %s", path)
		}
	}
	if res, b := e.do("PUT", "/v1/me/home-feed", u.AccessToken, map[string]string{"feed_id": homeF}); res.StatusCode != 204 {
		t.Fatalf("home feed: %d %s", res.StatusCode, b)
	}
	// The old token still says no home feed; the stream endpoint re-reads the database.
	if code, g := e.stream(u.AccessToken, homeF); code != 200 || g["rendition"] != "rt" || g["delay_seconds"] != float64(0) {
		t.Fatalf("home feed: %d %v", code, g)
	}
	if _, g := e.stream(u.AccessToken, otherF); g["rendition"] != "d60" {
		t.Fatalf("another feed at the home airport is still d60: %v", g)
	}
	// Changing home again inside 7 days is refused.
	if res, b := e.do("PUT", "/v1/me/home-feed", u.AccessToken, map[string]string{"feed_id": farF}); res.StatusCode != 409 || !strings.Contains(string(b), "home_feed_locked") {
		t.Fatalf("home change: %d %s", res.StatusCode, b)
	}
	// A premium user gets rt everywhere; an expired entitlement falls back to d60.
	p := e.newUser("USA")
	e.grant(p.User.ID, "monthly", time.Now().Add(-time.Minute))
	if _, g := e.stream(p.AccessToken, farF); g["rendition"] != "d60" {
		t.Fatalf("expired entitlement: %v", g)
	}
	e.grant(p.User.ID, "monthly", time.Now().Add(24*time.Hour))
	if _, g := e.stream(p.AccessToken, farF); g["rendition"] != "rt" {
		t.Fatalf("premium: %v", g)
	}
}

// The signed URL verifies with the relay's signer and expires within the token TTL.
func TestStreamGrantIsSigned(t *testing.T) {
	e := newEnv(t)
	feed := e.tempFeed("live", "live")
	u := e.newUser("USA")
	_, g := e.stream(u.AccessToken, feed)
	parts := strings.Split(strings.TrimPrefix(g["url"].(string), relayURL+"/v1/live/"), "/")
	if len(parts) != 4 || parts[0] != feed || parts[1] != "d60" {
		t.Fatalf("url parts %v", parts)
	}
	expSig := strings.SplitN(parts[2], ".", 2)
	var exp int64
	_, _ = fmt.Sscan(expSig[0], &exp)
	if err := e.sig.Verify(parts[0], parts[1], parts[2], time.Now(), true); err != nil {
		t.Fatalf("relay rejects grant: %v", err)
	}
	if d := time.Until(time.Unix(exp, 0)); d <= 0 || d > urlsign.TTL {
		t.Fatalf("expiry in %v", d)
	}
}

// L2: Canada pending feeds are invisible; disabled feeds are refused; offline is retryable.
func TestFeedVisibility(t *testing.T) {
	e := newEnv(t)
	u := e.newUser("CAN")
	if u.User.Market != "CA" {
		t.Fatalf("market %s", u.User.Market)
	}
	for _, p := range []string{"/v1/feeds/" + yyzTower, "/v1/feeds/" + yyzTower + "/stream"} {
		if res, _ := e.do("GET", p, u.AccessToken, nil); res.StatusCode != 404 {
			t.Fatalf("%s: %d", p, res.StatusCode)
		}
	}
	_, b := e.do("GET", "/v1/feeds?airport=CYYZ", u.AccessToken, nil)
	if strings.Contains(string(b), yyzTower) {
		t.Fatal("pending feed listed")
	}
	disabled := e.tempFeed("disabled", "live")
	if res, b := e.do("GET", "/v1/feeds/"+disabled+"/stream", u.AccessToken, nil); res.StatusCode != 403 || !strings.Contains(string(b), "feed_disabled") {
		t.Fatalf("disabled: %d %s", res.StatusCode, b)
	}
	// The feed itself disappears (contract: 200 or 404; the kill-switch drill checks 404).
	if res, b := e.do("GET", "/v1/feeds/"+disabled, u.AccessToken, nil); res.StatusCode != 404 {
		t.Fatalf("disabled feed lookup: %d %s", res.StatusCode, b)
	}
	offline := e.tempFeed("live", "offline")
	res, b := e.do("GET", "/v1/feeds/"+offline+"/stream", u.AccessToken, nil)
	if res.StatusCode != 503 || res.Header.Get("Retry-After") != "15" || !strings.Contains(string(b), "feed_offline") {
		t.Fatalf("offline: %d %s", res.StatusCode, b)
	}
	if res, _ := e.do("GET", "/v1/feeds/"+jfkTower, "", nil); res.StatusCode != 401 {
		t.Fatalf("no token: %d", res.StatusCode)
	}
}

// Market resolution and the UK/India edition notice.
func TestMarketsAndConfig(t *testing.T) {
	e := newEnv(t)
	uk := e.newUser("GBR")
	if uk.User.Market != "UK" || uk.User.Edition != "UK" {
		t.Fatalf("uk: %+v", uk.User)
	}
	res, b := e.do("GET", "/v1/config", uk.AccessToken, nil)
	if res.StatusCode != 200 || !strings.Contains(string(b), "UK law restricts receiving ATC radio") {
		t.Fatalf("config: %d %s", res.StatusCode, b)
	}
	// Unknown storefront: the trusted IP-country header decides.
	in := e.newUser("FRA", "CF-IPCountry", "IN")
	if in.User.Market != "IN" {
		t.Fatalf("in: %+v", in.User)
	}
	us := e.newUser("USA")
	_, b = e.do("GET", "/v1/config", us.AccessToken, nil)
	if strings.Contains(string(b), "Heads up") {
		t.Fatalf("US config shows a notice: %s", b)
	}
}

// A4: free users get three replays per UTC day; concurrent extra requests all fail.
func TestFreeReplayQuota(t *testing.T) {
	e := newEnv(t)
	u := e.newUser("USA")
	now := time.Now()
	from, to := now.Add(-10*time.Minute), now.Add(-5*time.Minute)
	for i := 3; i >= 1; i-- {
		code, m := e.history(u.AccessToken, jfkTower, from, to)
		if code != 200 || m["replays_left_today"] != float64(i-1) {
			t.Fatalf("replay %d: %d %v", 4-i, code, m)
		}
	}
	var wg sync.WaitGroup
	codes := make([]int, 2)
	bodies := make([]map[string]any, 2)
	for i := range 2 {
		wg.Go(func() { codes[i], bodies[i] = e.history(u.AccessToken, jfkTower, from, to) })
	}
	wg.Wait()
	for i := range 2 {
		if codes[i] != 402 || bodies[i]["code"] != "replay_quota" || bodies[i]["upgrade_context"] == nil {
			t.Fatalf("extra replay %d: %d %v", i, codes[i], bodies[i])
		}
	}
	// A burst from a fresh user: exactly three succeed.
	v := e.newUser("USA")
	results := make(chan int, 8)
	for range 8 {
		wg.Go(func() { c, _ := e.history(v.AccessToken, jfkTower, from, to); results <- c })
	}
	wg.Wait()
	close(results)
	ok := 0
	for c := range results {
		if c == 200 {
			ok++
		}
	}
	if ok != 3 {
		t.Fatalf("burst: %d succeeded, want 3", ok)
	}
}

// A6: monthly keeps 24 h; asking for 3 days ago is 402 tier_window naming annual's 30 days.
// Annual reaches it. Free history never runs ahead of the 60 s delay.
func TestReplayWindowsAndClamp(t *testing.T) {
	e := newEnv(t)
	feed := e.tempFeed("live", "live")
	now := time.Now().Truncate(time.Second)
	old := now.Add(-72 * time.Hour)
	for i, ts := range []time.Time{old.Add(time.Minute), now.Add(-5 * time.Minute), now.Add(-20 * time.Second)} {
		id := fmt.Sprintf("%032x", uuid.New())
		e.exec(`INSERT INTO transmission (id, feed_id, start_ts, end_ts, trace_id) VALUES ($1, $2, $3, $4, 'test')`, id, feed, ts, ts.Add(3*time.Second))
		if i == 1 {
			e.exec(`INSERT INTO transcript (transmission_id, model_version, text, words, confidence) VALUES ($1, 'test', 'united four five six', '[]', 0.9)`, id)
			e.exec(`INSERT INTO attribution (transmission_id, model_version, icao24, score, method) VALUES ($1, 'test', 'a1b2c3', 0.95, 'test')`, id)
		}
	}
	m := e.newUser("USA")
	e.grant(m.User.ID, "monthly", now.Add(30*24*time.Hour))
	code, body := e.history(m.AccessToken, feed, old, old.Add(30*time.Minute))
	if code != 402 || body["code"] != "tier_window" || !strings.Contains(fmt.Sprint(body["upgrade_context"]), "30 days") {
		t.Fatalf("monthly 3 days ago: %d %v", code, body)
	}
	a := e.newUser("USA")
	e.grant(a.User.ID, "annual", now.Add(365*24*time.Hour))
	if code, body := e.history(a.AccessToken, feed, old, old.Add(30*time.Minute)); code != 200 || len(body["transmissions"].([]any)) != 1 || body["replays_left_today"] != nil {
		t.Fatalf("annual 3 days ago: %d %v", code, body)
	}
	// Premium sees the last minute; free stops at now-60 s.
	if _, body := e.history(a.AccessToken, feed, now.Add(-10*time.Minute), now); len(body["transmissions"].([]any)) != 2 {
		t.Fatalf("premium recent: %v", body)
	}
	f := e.newUser("USA")
	code, body = e.history(f.AccessToken, feed, now.Add(-10*time.Minute), now)
	txs := body["transmissions"].([]any)
	if code != 200 || len(txs) != 1 {
		t.Fatalf("free recent: %d %v", code, body)
	}
	tx := txs[0].(map[string]any)
	if tx["transcript"].(map[string]any)["text"] != "united four five six" || tx["attribution"].(map[string]any)["icao24"] != "a1b2c3" {
		t.Fatalf("transmission: %v", tx)
	}
	// Blocked aircraft are never shown, even in history.
	e.exec(`INSERT INTO blocked_aircraft (id, icao24, source) VALUES ($1, 'a1b2c3', 'owner_request') ON CONFLICT DO NOTHING`, uuid.NewString())
	t.Cleanup(func() {
		_, _ = e.pg.Pool.Exec(context.Background(), `DELETE FROM blocked_aircraft WHERE icao24 = 'a1b2c3'`)
	})
	_, body = e.history(a.AccessToken, feed, now.Add(-10*time.Minute), now.Add(-time.Minute))
	attr := body["transmissions"].([]any)[0].(map[string]any)["attribution"].(map[string]any)
	if attr["icao24"] != nil {
		t.Fatalf("blocked aircraft shown: %v", attr)
	}
	if code, _ := e.history(f.AccessToken, feed, now.Add(-2*time.Hour), now); code != 400 {
		t.Fatalf("span over 60 min: %d", code)
	}
}

// Refresh tokens rotate; reusing a spent one revokes the whole family.
func TestRefreshRotation(t *testing.T) {
	e := newEnv(t)
	u := e.newUser("USA")
	body := func(rt string) map[string]any {
		return map[string]any{"device_id": "ignored-device", "storefront": "USA", "platform": "ios", "app_version": "1.0.0", "refresh_token": rt}
	}
	res, b := e.do("POST", "/v1/session", "", body(u.RefreshToken))
	var s2 session
	_ = json.Unmarshal(b, &s2)
	if res.StatusCode != 200 || s2.User.ID != u.User.ID || s2.RefreshToken == u.RefreshToken {
		t.Fatalf("rotate: %d %s", res.StatusCode, b)
	}
	if res, _ := e.do("POST", "/v1/session", "", body(u.RefreshToken)); res.StatusCode != 401 {
		t.Fatalf("reuse: %d", res.StatusCode)
	}
	if res, _ := e.do("POST", "/v1/session", "", body(s2.RefreshToken)); res.StatusCode != 401 {
		t.Fatalf("family not revoked: %d", res.StatusCode)
	}
}

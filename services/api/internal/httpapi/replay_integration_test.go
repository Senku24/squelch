package httpapi

// WP9/WP12/WP15 integration tests: replay positions, clips (A8 idempotency), search, airport
// requests, lessons, listening sessions + logbook, export and deletion (A9). Gated by
// API_TEST_DATABASE_URL (see integration_test.go).

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func decodeMap(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("decode %s: %v", b, err)
	}
	return m
}

func (e *env) positions(token, bbox string, from, to time.Time) (int, map[string]any) {
	q := url.Values{"bbox": {bbox}, "from": {from.UTC().Format(time.RFC3339)}, "to": {to.UTC().Format(time.RFC3339)}}
	res, b := e.do("GET", "/v1/positions?"+q.Encode(), token, nil)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return res.StatusCode, m
}

func trackIDs(m map[string]any) []string {
	var out []string
	ac, _ := m["aircraft"].([]any)
	for _, a := range ac {
		out = append(out, a.(map[string]any)["icao24"].(string))
	}
	return out
}

// Replay positions: tier window (402), free delay, and the block list.
func TestPositionsReplay(t *testing.T) {
	e := newEnv(t)
	a := e.newAircraft()
	now := time.Now().Truncate(time.Second)
	e.position(a.icao, a.callsign, "approach", now.Add(-10*time.Minute), 37.55)
	e.position(a.icao, a.callsign, "approach", now.Add(-20*time.Second), 37.56)
	bts := now.Add(-10 * time.Minute).Add(time.Second)
	e.position(blockedICAO, blockedReg, "cruise", bts, 37.5)
	t.Cleanup(func() {
		_, _ = e.pg.Pool.Exec(context.Background(), `DELETE FROM aircraft_position WHERE icao24 = $1 AND ts = $2`, blockedICAO, bts)
	})
	free := e.newUser("USA")
	premium := e.newUser("USA")
	e.grant(premium.User.ID, "annual", now.Add(24*time.Hour))
	bbox := "-122.8,37.2,-122.0,37.9"

	code, m := e.positions(premium.AccessToken, bbox, now.Add(-15*time.Minute), now)
	if code != 200 {
		t.Fatalf("premium: %d %v", code, m)
	}
	if ids := trackIDs(m); !slices.Contains(ids, a.icao) || slices.Contains(ids, blockedICAO) {
		t.Fatalf("premium tracks %v: want %s, never %s", ids, a.icao, blockedICAO)
	}
	countPoints := func(m map[string]any) int {
		for _, x := range m["aircraft"].([]any) {
			if x.(map[string]any)["icao24"] == a.icao {
				return len(x.(map[string]any)["points"].([]any))
			}
		}
		return 0
	}
	if n := countPoints(m); n != 2 {
		t.Errorf("premium points = %d, want 2", n)
	}
	code, m = e.positions(free.AccessToken, bbox, now.Add(-15*time.Minute), now)
	if code != 200 {
		t.Fatalf("free: %d %v", code, m)
	}
	if n := countPoints(m); n != 1 {
		t.Errorf("free points = %d, want 1 (the 20 s old point is inside the 60 s delay)", n)
	}
	if code, m = e.positions(free.AccessToken, bbox, now.Add(-48*time.Hour), now.Add(-47*time.Hour)); code != 402 || m["code"] != "tier_window" {
		t.Errorf("free 48 h ago: %d %v, want 402 tier_window", code, m)
	}
	if code, _ = e.positions(premium.AccessToken, "-125,30,-110,45", now.Add(-time.Hour), now); code != 400 {
		t.Errorf("huge bbox: %d, want 400", code)
	}
}

func (e *env) clip(token, key string, body map[string]any) (int, map[string]any) {
	res, b := e.do("POST", "/v1/clips", token, body, "Idempotency-Key", key)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return res.StatusCode, m
}

// A8: the same Idempotency-Key and body return the same clip; a different body is 422.
func TestClipsIdempotency(t *testing.T) {
	e := newEnv(t)
	feed := e.tempFeed("live", "live")
	now := time.Now().Truncate(time.Second)
	premium := e.newUser("USA")
	e.grant(premium.User.ID, "annual", now.Add(24*time.Hour))
	free := e.newUser("USA")
	t.Cleanup(func() {
		_, _ = e.pg.Pool.Exec(context.Background(), `DELETE FROM clip WHERE user_id = ANY($1::uuid[])`, []string{premium.User.ID, free.User.ID})
	})
	body := map[string]any{"feed_id": feed, "from": now.Add(-3 * time.Minute), "to": now.Add(-2 * time.Minute), "with_video": true}
	key := "k-" + uuid.NewString()

	code, first := e.clip(premium.AccessToken, key, body)
	if code != 201 || first["status"] != "pending" || first["share_slug"] == "" {
		t.Fatalf("first: %d %v", code, first)
	}
	if first["audio_url"] != nil {
		t.Errorf("pending clip has audio_url %v", first["audio_url"])
	}
	code, again := e.clip(premium.AccessToken, key, body)
	if code != 201 || again["id"] != first["id"] {
		t.Fatalf("repeat: %d %v, want same clip %v", code, again, first["id"])
	}
	other := map[string]any{"feed_id": feed, "from": now.Add(-4 * time.Minute), "to": now.Add(-2 * time.Minute)}
	if code, m := e.clip(premium.AccessToken, key, other); code != 422 || m["code"] != "conflict" {
		t.Errorf("reused key, other body: %d %v, want 422 conflict", code, m)
	}
	var n int
	if err := e.pg.Pool.QueryRow(context.Background(), `SELECT count(*) FROM clip WHERE user_id = $1`, premium.User.ID).Scan(&n); err != nil || n != 1 {
		t.Errorf("clip rows = %d (%v), want 1", n, err)
	}
	res, b := e.do("GET", "/v1/clips/"+first["share_slug"].(string), "", nil)
	if res.StatusCode != 200 || decodeMap(t, b)["id"] != first["id"] {
		t.Errorf("GET by slug: %d %s", res.StatusCode, b)
	}
	if res, _ := e.do("GET", "/v1/clips/zzzzzzzzzz", "", nil); res.StatusCode != 404 {
		t.Errorf("unknown slug: %d", res.StatusCode)
	}

	// Free: video is premium; audio share links are fine once past the 60 s delay.
	if code, m := e.clip(free.AccessToken, "f-"+uuid.NewString(), body); code != 402 || m["code"] != "upgrade_required" {
		t.Errorf("free video: %d %v, want 402 upgrade_required", code, m)
	}
	recent := map[string]any{"feed_id": feed, "from": now.Add(-50 * time.Second), "to": now.Add(-10 * time.Second)}
	if code, _ := e.clip(free.AccessToken, "f-"+uuid.NewString(), recent); code != 422 {
		t.Errorf("free inside delay: %d, want 422", code)
	}
	audio := map[string]any{"feed_id": feed, "from": now.Add(-3 * time.Minute), "to": now.Add(-2 * time.Minute)}
	if code, m := e.clip(free.AccessToken, "f-"+uuid.NewString(), audio); code != 201 {
		t.Errorf("free audio: %d %v", code, m)
	}
	long := map[string]any{"feed_id": feed, "from": now.Add(-10 * time.Minute), "to": now.Add(-2 * time.Minute)}
	if code, _ := e.clip(premium.AccessToken, "l-"+uuid.NewString(), long); code != 422 {
		t.Errorf("8 minute clip: %d, want 422", code)
	}
}

// Search: callsign forms, registration, airport first, never a blocked aircraft.
func TestSearchReplayForms(t *testing.T) {
	e := newEnv(t)
	a := e.newAircraft()
	num := fmt.Sprint(9000 + rand.IntN(999))
	cs := "UAL" + num
	now := time.Now()
	e.position(a.icao, cs, "cruise", now.Add(-90*time.Second), 37.6)
	premium := e.newUser("USA")
	e.grant(premium.User.ID, "annual", now.Add(24*time.Hour))

	queries := []string{cs, a.reg, strings.ToLower(a.reg)}
	var hasUA bool
	_ = e.pg.Pool.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM airline WHERE icao = 'UAL' AND iata = 'UA')`).Scan(&hasUA)
	if hasUA {
		queries = append(queries, "UA "+num, "UA"+num)
	}
	for _, q := range queries {
		code, m := e.search(premium.AccessToken, q)
		if code != 200 || !slices.Contains(flightIDs(m), a.icao) {
			t.Errorf("search %q: %d %v, want %s", q, code, flightIDs(m), a.icao)
		}
	}
	for _, q := range []string{blockedReg, blockedICAO} {
		if _, m := e.search(premium.AccessToken, q); slices.Contains(flightIDs(m), blockedICAO) {
			t.Errorf("search %q returned the blocked aircraft", q)
		}
	}
	code, m := e.search(premium.AccessToken, "SFO")
	if code != 200 || m["best"] != "airport" {
		t.Errorf("SFO: %d best=%v", code, m["best"])
	}
	if ap, _ := m["airports"].([]any); len(ap) == 0 || ap[0].(map[string]any)["icao"] != "KSFO" {
		t.Errorf("SFO airports: %v", m["airports"])
	}
}

// Airport requests: votes are idempotent; UK/IN airports are refused.
func TestAirportRequestsMarkets(t *testing.T) {
	e := newEnv(t)
	u := e.newUser("USA")
	t.Cleanup(func() {
		_, _ = e.pg.Pool.Exec(context.Background(), `DELETE FROM airport_request WHERE user_id = $1`, u.User.ID)
	})
	for i := 0; i < 2; i++ {
		if res, b := e.do("POST", "/v1/airport-requests", u.AccessToken, map[string]any{"airport_icao": "KSFO"}); res.StatusCode != 204 {
			t.Fatalf("vote %d: %d %s", i, res.StatusCode, b)
		}
	}
	res, b := e.do("GET", "/v1/airport-requests?airport=KSFO", u.AccessToken, nil)
	if res.StatusCode != 200 {
		t.Fatalf("list: %d %s", res.StatusCode, b)
	}
	reqs, _ := decodeMap(t, b)["requests"].([]any)
	if len(reqs) != 1 || reqs[0].(map[string]any)["you_voted"] != true {
		t.Errorf("requests: %v", reqs)
	}
	for _, icao := range []string{"EGLL", "VABB"} {
		res, b := e.do("POST", "/v1/airport-requests", u.AccessToken, map[string]any{"airport_icao": icao})
		if res.StatusCode != 422 || decodeMap(t, b)["code"] != "market_restricted" {
			t.Errorf("%s: %d %s, want 422 market_restricted", icao, res.StatusCode, b)
		}
	}
}

// Lessons: the first two per track are open to free users; later ones need premium.
func TestLessonsGateAndProgress(t *testing.T) {
	e := newEnv(t)
	track := "test-" + uuid.NewString()[:8]
	body := `{"lines":[{"speaker":"Tower","role":"atc","text":"Runway 28L, cleared to land"},{"quiz":{"prompt":"Which runway?","choices":["28L","28R"],"answer_index":0}}]}`
	var ids []string
	for i := 1; i <= 3; i++ {
		id := fmt.Sprintf("%s-%d", track, i)
		ids = append(ids, id)
		e.exec(`INSERT INTO lesson (id, edition, track, ordinal, title, free, content) VALUES ($1, 'US', $2, $3, $4, false, $5::jsonb)`,
			id, track, i, "Lesson "+fmt.Sprint(i), body)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = e.pg.Pool.Exec(ctx, `DELETE FROM lesson_progress WHERE lesson_id = ANY($1)`, ids)
		_, _ = e.pg.Pool.Exec(ctx, `DELETE FROM lesson WHERE id = ANY($1)`, ids)
	})
	free := e.newUser("USA")
	if res, b := e.do("GET", "/v1/lessons/"+ids[0], free.AccessToken, nil); res.StatusCode != 200 || len(decodeMap(t, b)["lines"].([]any)) != 2 {
		t.Errorf("open lesson: %d %s", res.StatusCode, b)
	}
	if res, b := e.do("GET", "/v1/lessons/"+ids[2], free.AccessToken, nil); res.StatusCode != 402 || decodeMap(t, b)["code"] != "upgrade_required" {
		t.Errorf("third lesson free: %d %s, want 402", res.StatusCode, b)
	}
	if res, b := e.do("PUT", "/v1/lessons/"+ids[1]+"/progress", free.AccessToken, map[string]any{"completed": true}); res.StatusCode != 204 {
		t.Errorf("progress: %d %s", res.StatusCode, b)
	}
	if res, _ := e.do("PUT", "/v1/lessons/"+ids[1]+"/progress", free.AccessToken, map[string]any{"step": 99}); res.StatusCode != 400 {
		t.Errorf("step out of range: %d, want 400", res.StatusCode)
	}
	res, b := e.do("GET", "/v1/lessons", free.AccessToken, nil)
	if res.StatusCode != 200 {
		t.Fatalf("list: %d %s", res.StatusCode, b)
	}
	for _, x := range decodeMap(t, b)["lessons"].([]any) {
		l := x.(map[string]any)
		if l["id"] == ids[1] && l["progress_step"] != l["steps"] {
			t.Errorf("completed lesson progress %v of %v", l["progress_step"], l["steps"])
		}
	}
	premium := e.newUser("USA")
	e.grant(premium.User.ID, "annual", time.Now().Add(24*time.Hour))
	if res, _ := e.do("GET", "/v1/lessons/"+ids[2], premium.AccessToken, nil); res.StatusCode != 200 {
		t.Errorf("third lesson premium: %d", res.StatusCode)
	}
}

func (e *env) listening(token, id string, start, end time.Time, tz string) (int, map[string]any) {
	res, b := e.do("POST", "/v1/sessions/listening", token, map[string]any{
		"id": id, "feed_id": jfkTower, "started_at": start.UTC(), "ended_at": end.UTC(), "tz": tz})
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return res.StatusCode, m
}

// Listening sessions are idempotent and feed the logbook; then export (A9 data access) and
// deletion (A9): the user row is anonymised, personal rows go, a repeat is still 202.
func TestLogbookExportDelete(t *testing.T) {
	e := newEnv(t)
	u := e.newUser("USA")
	now := time.Now().Truncate(time.Second)
	sid := uuid.NewString()
	for i := 0; i < 2; i++ {
		if code, m := e.listening(u.AccessToken, sid, now.Add(-40*time.Minute), now.Add(-10*time.Minute), "America/New_York"); code != 200 {
			t.Fatalf("listening %d: %d %v", i, code, m)
		}
	}
	if code, _ := e.listening(u.AccessToken, uuid.NewString(), now.Add(time.Hour), now.Add(2*time.Hour), "America/New_York"); code != 400 {
		t.Errorf("future session: %d, want 400", code)
	}
	if code, _ := e.listening(u.AccessToken, uuid.NewString(), now.Add(-time.Hour), now.Add(-50*time.Minute), "Not/AZone"); code != 400 {
		t.Errorf("bad tz: %d, want 400", code)
	}
	other := e.newUser("USA")
	if code, _ := e.listening(other.AccessToken, sid, now.Add(-40*time.Minute), now.Add(-10*time.Minute), ""); code != 409 && code != 422 {
		t.Errorf("another user's session id: %d, want a conflict", code)
	}

	res, b := e.do("GET", "/v1/me/logbook", u.AccessToken, nil)
	if res.StatusCode != 200 {
		t.Fatalf("logbook: %d %s", res.StatusCode, b)
	}
	lb := decodeMap(t, b)
	if h, _ := lb["hours_listened"].(float64); h < 0.49 || h > 0.51 {
		t.Errorf("hours_listened = %v, want 0.5 (repeat not double counted)", lb["hours_listened"])
	}
	if lb["airports_heard"] != float64(1) || lb["streak_days"] != float64(1) {
		t.Errorf("logbook: %v", lb)
	}

	res, b = e.do("GET", "/v1/me/export", u.AccessToken, nil)
	if res.StatusCode != 200 {
		t.Fatalf("export: %d %s", res.StatusCode, b)
	}
	if !strings.Contains(string(b), sid) {
		t.Errorf("export lacks the listening session: %s", b)
	}

	for i := 0; i < 2; i++ {
		if res, b := e.do("DELETE", "/v1/me", u.AccessToken, nil); res.StatusCode != 202 {
			t.Fatalf("delete %d: %d %s", i, res.StatusCode, b)
		}
	}
	ctx := context.Background()
	var device string
	var deleted bool
	if err := e.pg.Pool.QueryRow(ctx, `SELECT device_id, deleted_at IS NOT NULL FROM app_user WHERE id = $1`, u.User.ID).Scan(&device, &deleted); err != nil {
		t.Fatal(err)
	}
	if !deleted || !strings.HasPrefix(device, "deleted:") {
		t.Errorf("user not anonymised: device=%q deleted=%v", device, deleted)
	}
	var sessions, audits int
	_ = e.pg.Pool.QueryRow(ctx, `SELECT count(*) FROM listening_session WHERE user_id = $1`, u.User.ID).Scan(&sessions)
	_ = e.pg.Pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'user.delete' AND target = $1`, "app_user:"+u.User.ID).Scan(&audits)
	if sessions != 0 || audits != 1 {
		t.Errorf("after delete: sessions=%d audits=%d, want 0 and 1", sessions, audits)
	}
}

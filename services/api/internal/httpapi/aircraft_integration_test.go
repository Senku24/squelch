package httpapi

// WP7 integration tests: /aircraft/{icao24}, /search flights and the block list, plus the
// store reads the WebSocket gateway uses. Gated by API_TEST_DATABASE_URL (see integration_test.go).

import (
	"context"
	"encoding/json"
	"math"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

const blockedICAO, blockedReg = "a81c3e", "N617XY" // seed: LADD Cessna

type tempAircraft struct{ icao, reg, callsign string }

// newAircraft adds a registry row (removed with its positions on cleanup).
func (e *env) newAircraft() tempAircraft {
	h := strings.ReplaceAll(uuid.NewString(), "-", "")
	a := tempAircraft{icao: "f" + h[:5], reg: "NT" + strings.ToUpper(h[5:10]), callsign: "Q" + strings.ToUpper(h[10:15]) + "1"}
	e.exec(`INSERT INTO aircraft (icao24, registration, type_code, operator_icao, category) VALUES ($1, $2, 'B738', 'UAL', 'A3')`, a.icao, a.reg)
	e.t.Cleanup(func() {
		ctx := context.Background()
		_, _ = e.pg.Pool.Exec(ctx, `DELETE FROM aircraft_position WHERE icao24 = $1`, a.icao)
		_, _ = e.pg.Pool.Exec(ctx, `DELETE FROM blocked_aircraft WHERE registration = $1`, a.reg)
		_, _ = e.pg.Pool.Exec(ctx, `DELETE FROM aircraft WHERE icao24 = $1`, a.icao)
	})
	return a
}

// position inserts one fused position (the caller cleans up, or newAircraft does).
func (e *env) position(icao, callsign, phase string, ts time.Time, lat float64) {
	e.exec(`INSERT INTO aircraft_position (icao24, ts, lat, lon, alt_ft, gs_kt, track_deg, callsign, on_ground, phase, source)
		VALUES ($1, $2, $3, -122.3, 3000, 160, 280, $4, false, $5, 'own')`, icao, ts, lat, callsign, phase)
}

func (e *env) aircraft(token, icao string) (int, map[string]any) {
	res, b := e.do("GET", "/v1/aircraft/"+icao, token, nil)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return res.StatusCode, m
}

func (e *env) search(token, q string, extra ...string) (int, map[string]any) {
	v := url.Values{"q": {q}}
	for i := 0; i+1 < len(extra); i += 2 {
		v.Set(extra[i], extra[i+1])
	}
	res, b := e.do("GET", "/v1/search?"+v.Encode(), token, nil)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return res.StatusCode, m
}

func flightIDs(m map[string]any) []string {
	var out []string
	fl, _ := m["flights"].([]any)
	for _, f := range fl {
		out = append(out, f.(map[string]any)["icao24"].(string))
	}
	return out
}

// WP7 acceptance: the blocked aircraft never appears, even when a position row exists.
func TestAircraftBlockedNeverReturned(t *testing.T) {
	e := newEnv(t)
	ts := time.Now().Add(-2 * time.Minute).Truncate(time.Millisecond)
	e.position(blockedICAO, "N617XY", "cruise", ts, 37.5) // ingest would never store it: defense in depth
	t.Cleanup(func() {
		_, _ = e.pg.Pool.Exec(context.Background(), `DELETE FROM aircraft_position WHERE icao24 = $1 AND ts = $2`, blockedICAO, ts)
	})
	free := e.newUser("USA")
	premium := e.newUser("USA")
	e.grant(premium.User.ID, "annual", time.Now().Add(24*time.Hour))
	for _, tok := range []string{free.AccessToken, premium.AccessToken} {
		if code, m := e.aircraft(tok, blockedICAO); code != 404 || m["code"] != "not_found" {
			t.Fatalf("/aircraft/a81c3e: %d %v", code, m)
		}
		if code, _ := e.aircraft(tok, "A81C3E"); code != 404 {
			t.Fatalf("/aircraft/A81C3E: %d", code)
		}
		for _, q := range []string{blockedReg, blockedICAO, "n617xy", "N617"} {
			code, m := e.search(tok, q)
			if code != 200 || len(flightIDs(m)) != 0 {
				t.Fatalf("search %q: %d %v", q, code, m)
			}
		}
	}
	blocked, err := e.pg.BlockedICAO(context.Background())
	if err != nil || !blocked[blockedICAO] {
		t.Fatalf("BlockedICAO = %v, %v", blocked, err)
	}
}

func TestAircraftWithPositionAndTierDelay(t *testing.T) {
	e := newEnv(t)
	a := e.newAircraft()
	now := time.Now()
	e.position(a.icao, a.callsign, "descent", now.Add(-2*time.Minute), 37.1)
	e.position(a.icao, a.callsign, "approach", now.Add(-10*time.Second), 37.2)
	free := e.newUser("USA")

	code, m := e.aircraft(free.AccessToken, a.icao)
	if code != 200 {
		t.Fatalf("free: %d %v", code, m)
	}
	pos, _ := m["position"].(map[string]any)
	// Free users see positions on the 60 s delay: the -10 s row is not visible yet.
	if m["phase"] != "descent" || m["callsign"] != a.callsign || m["registration"] != a.reg || m["type_code"] != "B738" ||
		m["operator_icao"] != "UAL" || pos == nil || math.Abs(pos["lat"].(float64)-37.1) > 1e-4 {
		t.Fatalf("free aircraft = %v", m)
	}
	for _, k := range []string{"flight_number", "origin", "destination", "summary", "controlling_feed_id"} {
		if v, ok := m[k]; !ok || v != nil {
			t.Fatalf("%s = %v (present %v), want null", k, v, ok)
		}
	}
	premium := e.newUser("USA")
	e.grant(premium.User.ID, "monthly", now.Add(24*time.Hour))
	if code, m := e.aircraft(premium.AccessToken, a.icao); code != 200 || m["phase"] != "approach" {
		t.Fatalf("premium: %d %v", code, m)
	}

	// Registry row without a recent position: 200 without position.
	b := e.newAircraft()
	e.position(b.icao, b.callsign, "cruise", now.Add(-45*time.Minute), 37) // outside the 30 min window
	if code, m := e.aircraft(free.AccessToken, b.icao); code != 200 || m["position"] != nil || m["registration"] != b.reg {
		t.Fatalf("no recent position: %d %v", code, m)
	}
	// Unknown and malformed.
	if code, _ := e.aircraft(free.AccessToken, "f00000"); code != 404 {
		t.Fatalf("unknown: %d", code)
	}
	if code, _ := e.aircraft(free.AccessToken, "zzz"); code != 404 {
		t.Fatalf("malformed: %d", code)
	}
}

func TestAircraftBlockedByRegistration(t *testing.T) {
	e := newEnv(t)
	a := e.newAircraft()
	e.position(a.icao, a.callsign, "cruise", time.Now().Add(-2*time.Minute), 37)
	u := e.newUser("USA")
	if code, _ := e.aircraft(u.AccessToken, a.icao); code != 200 {
		t.Fatalf("before block: %d", code)
	}
	if _, m := e.search(u.AccessToken, a.callsign[:5]); len(flightIDs(m)) != 1 {
		t.Fatalf("search before block: %v", m)
	}
	e.exec(`INSERT INTO blocked_aircraft (id, registration, source) VALUES ($1, $2, 'privacy_request')`, uuid.NewString(), a.reg)
	if code, _ := e.aircraft(u.AccessToken, a.icao); code != 404 {
		t.Fatalf("blocked by registration: %d", code)
	}
	for _, q := range []string{a.callsign[:5], a.reg, a.icao} {
		if _, m := e.search(u.AccessToken, q); len(flightIDs(m)) != 0 {
			t.Fatalf("search %q after block: %v", q, m)
		}
	}
	blocked, err := e.pg.BlockedICAO(context.Background())
	if err != nil || !blocked[a.icao] {
		t.Fatalf("BlockedICAO misses the registration block: %v", err)
	}
}

func TestSearchFlights(t *testing.T) {
	e := newEnv(t)
	a := e.newAircraft()
	now := time.Now()
	e.position(a.icao, a.callsign, "climb", now.Add(-3*time.Minute), 37)
	u := e.newUser("USA")

	for _, q := range []string{a.callsign[:5], strings.ToLower(a.callsign), " " + a.callsign[:3] + " " + a.callsign[3:6] + " ", a.reg, strings.ToLower(a.reg), a.icao} {
		code, m := e.search(u.AccessToken, q)
		ids := flightIDs(m)
		if code != 200 || len(ids) == 0 || ids[0] != a.icao {
			t.Fatalf("search %q: %d %v", q, code, m)
		}
		if ap, ok := m["airports"].([]any); !ok || len(ap) != 0 {
			t.Fatalf("airports = %v", m["airports"])
		}
		if c, ok := m["centers"].([]any); !ok || len(c) != 0 {
			t.Fatalf("centers = %v", m["centers"])
		}
	}
	// LIKE wildcards are literal.
	if _, m := e.search(u.AccessToken, "Q%"); len(flightIDs(m)) != 0 {
		t.Fatalf("wildcard matched: %v", m)
	}
	// Callsigns heard more than 15 minutes ago are not "live now".
	b := e.newAircraft()
	e.position(b.icao, b.callsign, "cruise", now.Add(-20*time.Minute), 37)
	if _, m := e.search(u.AccessToken, b.callsign); len(flightIDs(m)) != 0 {
		t.Fatalf("stale callsign found: %v", m)
	}
	// type=airports skips flights; validation.
	if code, m := e.search(u.AccessToken, a.callsign, "type", "airports"); code != 200 || len(flightIDs(m)) != 0 {
		t.Fatalf("type=airports: %d %v", code, m)
	}
	for _, q := range []string{"a", "  b ", strings.Repeat("x", 65)} {
		if code, _ := e.search(u.AccessToken, q); code != 400 {
			t.Fatalf("q=%q: %d", q, code)
		}
	}
	if code, _ := e.search(u.AccessToken, "UAL", "type", "boats"); code != 400 {
		t.Fatalf("bad type: %d", code)
	}
}

// Store reads used by the WebSocket delay policy.
func TestHomeAndFeedStatus(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	u := e.newUser("USA")
	h, err := e.pg.Home(ctx, u.User.ID)
	if err != nil || h.FeedID != nil || h.HasPoint {
		t.Fatalf("no home: %+v %v", h, err)
	}
	e.exec(`UPDATE app_user SET home_feed_id = $2 WHERE id = $1`, u.User.ID, jfkTower)
	if h, err = e.pg.Home(ctx, u.User.ID); err != nil || !h.HasPoint || math.Abs(h.Lat-40.6413) > 1e-4 || math.Abs(h.Lon+73.7781) > 1e-4 {
		t.Fatalf("JFK home: %+v %v", h, err)
	}
	// A feed whose facility has no airport falls back to the facility geometry.
	fac, feed := uuid.NewString(), uuid.NewString()
	e.exec(`INSERT INTO facility (id, kind, ident, name, market, geometry_geojson) VALUES ($1, 'artcc', $2, 'Test Center', 'US',
		'{"type":"Polygon","coordinates":[[[-125,35],[-119,35],[-119,41],[-125,41],[-125,35]]]}')`, fac, "T"+fac[:5])
	e.exec(`INSERT INTO feed (id, facility_id, kind, label, frequency_khz, market, legal_status) VALUES ($1, $2, 'center', 'Test Ctr', 127500, 'US', 'live')`, feed, fac)
	t.Cleanup(func() {
		_, _ = e.pg.Pool.Exec(ctx, `UPDATE app_user SET home_feed_id = NULL WHERE home_feed_id = $1`, feed)
		_, _ = e.pg.Pool.Exec(ctx, `DELETE FROM feed WHERE id = $1`, feed)
		_, _ = e.pg.Pool.Exec(ctx, `DELETE FROM facility WHERE id = $1`, fac)
	})
	e.exec(`UPDATE app_user SET home_feed_id = $2 WHERE id = $1`, u.User.ID, feed)
	if h, err = e.pg.Home(ctx, u.User.ID); err != nil || !h.HasPoint || h.Lat != 38 || h.Lon != -122 {
		t.Fatalf("geometry home: %+v %v", h, err)
	}
	if st, err := e.pg.FeedLegalStatus(ctx, yyzTower); err != nil || st != "pending_legal" {
		t.Fatalf("YYZ: %q %v", st, err)
	}
	if st, err := e.pg.FeedLegalStatus(ctx, jfkTower); err != nil || st != "live" {
		t.Fatalf("JFK: %q %v", st, err)
	}
	if _, err := e.pg.Home(ctx, uuid.NewString()); err == nil {
		t.Fatal("unknown user has a home")
	}
}

// Package e2e runs WP7's acceptance checks against the local stack (Postgres + Redpanda):
//
//   - a blocked icao24 (and a registration-blocked aircraft from adsb.lol) never reaches
//     aircraft_position or positions.fused;
//   - an adsb.lol outage (HTTP 500s) keeps own-receiver coverage flowing, the circuit breaker
//     opens, and adsb.lol coverage resumes when the API recovers.
//
// Run with `make e2e-stack`, or: FUSION_E2E=1 go test -count=1 -v ./e2e/
package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/fusion/internal/app"
	"github.com/squelch/squelch/services/fusion/internal/config"
)

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

const (
	ownIcao     = "f0e2c3" // own receivers only
	lolIcao     = "f0e2a1" // adsb.lol only
	lolBlocked  = "f0e2b2" // adsb.lol, blocked by registration
	blockedReg  = "N0E2EB" // distinct from the store tests' N0TST* rows (packages run in parallel)
	seedBlocked = "a81c3e" // dev seed LADD aircraft (simulator normal_tower)
)

type fakeLol struct {
	healthy atomic.Bool
	hits5xx atomic.Int32
	hitsOK  atomic.Int32
}

func (f *fakeLol) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.Path, "/v2/lat/") {
		http.NotFound(w, r)
		return
	}
	if !f.healthy.Load() {
		f.hits5xx.Add(1)
		http.Error(w, "upstream down", http.StatusInternalServerError)
		return
	}
	f.hitsOK.Add(1)
	now := time.Now().UnixMilli()
	_, _ = fmt.Fprintf(w, `{"now":%d,"ac":[
	 {"hex":%q,"flight":"TST900 ","r":"N0E2EL","t":"C25B","category":"A2","lat":37.70,"lon":-122.20,"alt_baro":9000,"gs":250,"track":300,"baro_rate":0,"seen_pos":0.2,"dbFlags":0},
	 {"hex":%q,"r":%q,"lat":37.71,"lon":-122.21,"alt_baro":4000,"gs":120,"track":90,"seen_pos":0.3,"dbFlags":0},
	 {"hex":%q,"r":"N617XY","lat":37.55,"lon":-122.29,"alt_baro":2500,"gs":105,"track":330,"seen_pos":0.5,"dbFlags":0}
	]}`, now, lolIcao, lolBlocked, blockedReg, seedBlocked)
}

func TestAcceptance(t *testing.T) {
	if os.Getenv("FUSION_E2E") == "" {
		t.Skip("set FUSION_E2E=1 (needs the local stack: make dev or make e2e-stack)")
	}
	dbURL := envOr("DATABASE_URL", "postgres://squelch:squelch@localhost:55432/squelch?sslmode=disable")
	brokers := strings.Split(envOr("KAFKA_BROKERS", "localhost:19092"), ",")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	db, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	clean := func() {
		c := context.Background()
		_, _ = db.Exec(c, `DELETE FROM aircraft_position WHERE icao24 IN ($1, $2, $3)`, ownIcao, lolIcao, lolBlocked)
		_, _ = db.Exec(c, `DELETE FROM aircraft WHERE icao24 IN ($1, $2, $3)`, ownIcao, lolIcao, lolBlocked)
		_, _ = db.Exec(c, `DELETE FROM blocked_aircraft WHERE registration = $1`, blockedReg)
	}
	clean()
	t.Cleanup(clean)
	if _, err := db.Exec(ctx, `INSERT INTO blocked_aircraft (id, registration, source) VALUES (gen_random_uuid(), $1, 'owner_request')`, blockedReg); err != nil {
		t.Fatal(err)
	}
	var seeded bool
	if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM blocked_aircraft WHERE icao24 = $1)`, seedBlocked).Scan(&seeded); err != nil || !seeded {
		t.Fatalf("dev seed missing blocked %s (run make seed): %v", seedBlocked, err)
	}

	run := fmt.Sprintf("e2e-%d", rand.Uint32())
	rawTopic, fusedTopic := "positions.raw."+run, "positions.fused."+run
	admin, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	adm := kadm.NewClient(admin)
	if _, err := adm.CreateTopics(ctx, 4, 1, nil, rawTopic, fusedTopic); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = adm.DeleteTopics(context.Background(), rawTopic, fusedTopic) })

	lol := &fakeLol{}
	srv := httptest.NewServer(lol)
	defer srv.Close()

	cfg, err := config.Load(func(k string) string {
		return map[string]string{
			"DATABASE_URL": dbURL, "KAFKA_BROKERS": strings.Join(brokers, ","), "FUSION_METRICS_ADDR": "127.0.0.1:0",
			"FUSION_GROUP": "fusion-" + run, "FUSION_TOPIC_RAW": rawTopic, "FUSION_TOPIC_FUSED": fusedTopic,
			"FUSION_FROM_START": "true", "ADSBLOL_BASE_URL": srv.URL, "ADSBLOL_AREAS": "KSFO:37.6213,-122.3790,40",
			"ADSBLOL_DAILY_BUDGET": "86400", "ADSBLOL_MIN_INTERVAL": "1s", "ADSBLOL_BREAKER_COOLDOWN": "2s",
		}[k]
	})
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	appCtx, stopApp := context.WithCancel(ctx)
	addrs := make(chan app.Addrs, 1)
	appDone := make(chan error, 1)
	go func() { appDone <- app.Run(appCtx, cfg, log, "e2e", func(a app.Addrs) { addrs <- a }) }()
	var ops string
	select {
	case a := <-addrs:
		ops = a.Ops
	case err := <-appDone:
		t.Fatalf("fusion did not start: %v", err)
	}
	defer func() {
		stopApp()
		if err := <-appDone; err != nil {
			t.Errorf("fusion stopped with: %v", err)
		}
	}()

	// Own receivers: one fix per second for the own aircraft and the seeded LADD aircraft, as
	// ingest would publish them (ingest drops blocked ones itself; fusion must too).
	prod, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
	if err != nil {
		t.Fatal(err)
	}
	defer prod.Close()
	var wg sync.WaitGroup
	feedCtx, stopFeed := context.WithCancel(ctx)
	defer stopFeed()
	wg.Go(func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for i := 0; ; i++ {
			ts := time.Now().UTC()
			for _, icao := range []string{ownIcao, seedBlocked} {
				alt, gs, trk := 1900-i*20, 150.0, 284.0
				b, _ := json.Marshal(contracts.TopicPositionRaw{SchemaVersion: 1, Icao24: icao, Ts: ts,
					Lat: 37.5654 + float64(i)*0.0005, Lon: -122.2454 - float64(i)*0.0012, AltFt: &alt, GsKt: &gs,
					TrackDeg: &trk, Callsign: ptr("TST574"), Source: "own"})
				if err := prod.ProduceSync(feedCtx, &kgo.Record{Topic: rawTopic, Key: []byte(icao), Value: b}).FirstErr(); err != nil && feedCtx.Err() == nil {
					t.Errorf("produce: %v", err)
				}
			}
			select {
			case <-feedCtx.Done():
				return
			case <-tick.C:
			}
		}
	})

	count := func(icao string) (n int) {
		_ = db.QueryRow(ctx, `SELECT count(*) FROM aircraft_position WHERE icao24 = $1`, icao).Scan(&n)
		return n
	}
	waitFor := func(what string, d time.Duration, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(d)
		for !ok() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(250 * time.Millisecond)
		}
	}

	// Phase 1: adsb.lol is down. Own coverage flows at 1 Hz; the breaker opens.
	waitFor("own-receiver rows during the adsb.lol outage", 30*time.Second, func() bool { return count(ownIcao) >= 6 })
	if lol.hits5xx.Load() < 3 {
		t.Fatalf("adsb.lol saw %d requests during the outage, want >= 3", lol.hits5xx.Load())
	}
	m := scrape(t, ops)
	if !strings.Contains(m, `adsblol_requests_total{result="http_5xx"}`) || !strings.Contains(m, `adsblol_requests_total{result="skipped_open"}`) {
		t.Fatalf("breaker never opened; metrics:\n%s", grep(m, "adsblol_"))
	}
	if count(lolIcao) != 0 {
		t.Fatal("adsb.lol aircraft stored while adsb.lol was down")
	}
	var phase, source string
	if err := db.QueryRow(ctx, `SELECT phase, source FROM aircraft_position WHERE icao24 = $1 ORDER BY ts DESC LIMIT 1`, ownIcao).
		Scan(&phase, &source); err != nil || source != "own" || phase == "" {
		t.Fatalf("own row: phase %q source %q err %v", phase, source, err)
	}
	var gap float64 // 1 Hz: consecutive rows exactly one second apart
	if err := db.QueryRow(ctx, `SELECT max(d) FROM (SELECT extract(epoch FROM ts - lag(ts) OVER (ORDER BY ts)) d FROM aircraft_position WHERE icao24 = $1) x`, ownIcao).
		Scan(&gap); err != nil || gap > 2 {
		t.Fatalf("own rows not at 1 Hz: max gap %.1f s (%v)", gap, err)
	}

	// Phase 2: adsb.lol recovers; its coverage resumes after the next probe.
	lol.healthy.Store(true)
	waitFor("adsb.lol rows after recovery", 45*time.Second, func() bool { return count(lolIcao) >= 3 })
	if err := db.QueryRow(ctx, `SELECT source FROM aircraft_position WHERE icao24 = $1 LIMIT 1`, lolIcao).Scan(&source); err != nil || source != "adsblol" {
		t.Fatalf("adsb.lol row source %q (%v)", source, err)
	}
	var typeCode string
	_ = db.QueryRow(ctx, `SELECT coalesce(type_code, '') FROM aircraft WHERE icao24 = $1`, lolIcao).Scan(&typeCode)
	if typeCode != "C25B" {
		t.Fatalf("registry not completed from adsb.lol: type %q", typeCode)
	}
	time.Sleep(2 * time.Second)
	stopFeed()
	wg.Wait()

	// Blocked aircraft: never stored...
	for _, icao := range []string{seedBlocked, lolBlocked} {
		if n := count(icao); n != 0 {
			t.Fatalf("blocked %s has %d stored positions", icao, n)
		}
	}
	// ...and never published.
	seen := consume(t, ctx, brokers, fusedTopic)
	for _, icao := range []string{seedBlocked, lolBlocked} {
		if seen[icao] > 0 {
			t.Fatalf("blocked %s published %d times on positions.fused", icao, seen[icao])
		}
	}
	if seen[ownIcao] == 0 || seen[lolIcao] == 0 {
		t.Fatalf("positions.fused missing aircraft: %v", seen)
	}
	m = scrape(t, ops)
	if !strings.Contains(m, `fusion_positions_in_total{result="blocked",source="own"}`) ||
		!strings.Contains(m, `adsblol_positions_total{result="blocked"}`) {
		t.Fatalf("block-list drops not counted:\n%s", grep(m, "blocked"))
	}
	t.Logf("own rows %d, adsb.lol rows %d, adsb.lol 5xx %d ok %d, fused %v", count(ownIcao), count(lolIcao),
		lol.hits5xx.Load(), lol.hitsOK.Load(), seen)
}

func consume(t *testing.T, ctx context.Context, brokers []string, topic string) map[string]int {
	t.Helper()
	cl, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.ConsumeTopics(topic), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	seen := map[string]int{}
	idle := 0
	for idle < 3 {
		pctx, cancel := context.WithTimeout(ctx, time.Second)
		f := cl.PollFetches(pctx)
		cancel()
		n := 0
		f.EachRecord(func(r *kgo.Record) {
			n++
			var m contracts.TopicPositionFused
			if json.Unmarshal(r.Value, &m) == nil {
				if m.Phase == "" || m.Source == nil {
					t.Errorf("fused message without phase/source: %s", r.Value)
				}
				seen[m.Icao24]++
			}
		})
		if n == 0 {
			idle++
		}
	}
	return seen
}

func scrape(t *testing.T, addr string) string {
	t.Helper()
	resp, err := http.Get("http://" + addr + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func grep(s, sub string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if strings.Contains(l, sub) && !strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

func ptr[T any](v T) *T { return &v }

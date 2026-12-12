// Package e2e runs ingest in-process against the local stack (make dev migrate seed) and drives
// it with tools/simulator. It covers WP5 acceptance C2: a receiver drop is backfilled exactly
// (live + backfill frames = everything the receiver captured, no overlap) and the feed goes
// offline within 60 s after the receiver stops.
//
//	INGEST_E2E=1 go test -count=1 ./e2e/
package e2e

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/squelch/squelch/services/ingest/internal/app"
	"github.com/squelch/squelch/services/ingest/internal/config"
)

var feeds = []string{"0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b", "30000000-0000-7000-8000-000000000002"} // receiver_drop.yaml

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func freePort(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

func TestReceiverDropBackfillAndOffline(t *testing.T) {
	if os.Getenv("INGEST_E2E") == "" {
		t.Skip("set INGEST_E2E=1 with the local stack running (make dev migrate seed)")
	}
	speed := envOr("INGEST_E2E_SPEED", "10")
	edgeAddr := freePort(t)
	_, edgePort, _ := net.SplitHostPort(edgeAddr)
	internalAddr, opsAddr := freePort(t), freePort(t)
	env := map[string]string{
		"INGEST_INSTANCE_ID":   "ingest-e2e",
		"INGEST_EDGE_ADDR":     edgeAddr,
		"INGEST_PUBLIC_URL":    "https://localhost:" + edgePort,
		"INGEST_INTERNAL_ADDR": internalAddr,
		"INGEST_LIVE_URL":      "http://" + internalAddr,
		"INGEST_METRICS_ADDR":  opsAddr,
		"INGEST_DEV_PKI":       "true",
		"INTERNAL_TOKEN":       "e2e-internal-token-0123456789",
		"DATABASE_URL":         envOr("DATABASE_URL", "postgres://squelch:squelch@localhost:55432/squelch?sslmode=disable"),
		"REDIS_URL":            envOr("REDIS_URL", "redis://localhost:56379/0"),
		"KAFKA_BROKERS":        envOr("KAFKA_BROKERS", "localhost:19092"),
		"S3_ENDPOINT":          envOr("S3_ENDPOINT", "http://localhost:9000"),
		"S3_BUCKET":            envOr("S3_BUCKET", "squelch-dev"),
		"S3_ACCESS_KEY":        envOr("S3_ACCESS_KEY", "minioadmin"),
		"S3_SECRET_KEY":        envOr("S3_SECRET_KEY", "minioadmin"),
	}
	cfg, err := config.Load(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	started := make(chan app.Addrs, 1)
	runErr := make(chan error, 1)
	go func() { runErr <- app.Run(ctx, cfg, log, "e2e", func(a app.Addrs) { started <- a }) }()
	select {
	case <-started:
	case err := <-runErr:
		t.Fatalf("ingest did not start: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("ingest start timed out")
	}
	waitReady(t, "http://"+opsAddr+"/readyz")

	pool, err := pgxpool.New(ctx, env["DATABASE_URL"])
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	// An accelerated run stamps audio up to the scenario length ahead of the wall clock. Clear what
	// a previous run left there: transmission ids derive from start times, so a rerun within that
	// window would collide (ON CONFLICT DO NOTHING) and under-count.
	if _, err := pool.Exec(ctx, `DELETE FROM transmission WHERE feed_id = ANY($1::uuid[])
		AND start_ts > now() - interval '1 minute' AND start_ts < now() + interval '1 hour'`, feeds); err != nil {
		t.Fatal(err)
	}
	testStart := time.Now().Add(-5 * time.Second)

	// Play receiver_drop through ingest.
	sim := exec.CommandContext(ctx, "go", "run", ".", "run", "--speed", speed, "--target", "wss://localhost:"+edgePort+"/v1/edge",
		"scenarios/receiver_drop.yaml")
	sim.Dir = "../../../tools/simulator"
	sim.Env = append(os.Environ(), "SQUELCH_SIM_TTS="+envOr("SQUELCH_SIM_TTS", "synth"))
	var simErr bytes.Buffer
	sim.Stderr = &simErr
	if err := sim.Run(); err != nil {
		t.Fatalf("simulator: %v\n%s", err, simErr.String())
	}
	simEnd := time.Now()
	out := simErr.String()
	live := parseMap(t, out, "frames")
	buffered := parseMap(t, out, "buffered")
	t.Logf("simulator: live=%v buffered=%v", live, buffered)
	if strings.Contains(out, "backfill_errors") {
		t.Fatalf("simulator backfill errors:\n%s", out)
	}

	for _, feed := range feeds {
		rows, err := pool.Query(ctx, `
			SELECT source::text, frames,
			       floor(extract(epoch FROM start_ts) * 1000)::bigint, floor(extract(epoch FROM end_ts) * 1000)::bigint
			FROM transmission WHERE feed_id = $1 AND created_at >= $2 ORDER BY start_ts`, feed, testStart)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]int{}
		var prevEnd int64
		n := 0
		for rows.Next() {
			var src string
			var frames int
			var start, end int64
			if err := rows.Scan(&src, &frames, &start, &end); err != nil {
				t.Fatal(err)
			}
			if n > 0 && start < prevEnd {
				t.Errorf("feed %s: transmission at %d overlaps the previous one ending %d", feed, start, prevEnd)
			}
			got[src] += frames
			prevEnd = end
			n++
		}
		rows.Close()
		if got["backfill"] == 0 {
			t.Errorf("feed %s: no backfill rows (the drop gap was not filled)", feed)
		}
		if total, want := got["live"]+got["backfill"], live[feed]+buffered[feed]; total != want {
			t.Errorf("feed %s: stored %d frames (live %d + backfill %d), receiver captured %d (live %d + buffered %d)",
				feed, total, got["live"], got["backfill"], want, live[feed], buffered[feed])
		}
	}

	// The receiver is gone: the feed must be offline within 60 s.
	deadline := simEnd.Add(60 * time.Second)
	for {
		var state string
		_ = pool.QueryRow(ctx, `SELECT state FROM feed_status WHERE feed_id = $1`, feeds[0]).Scan(&state)
		if state == "offline" {
			t.Logf("offline %.1fs after the receiver stopped", time.Since(simEnd).Seconds())
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("feed state %q 60 s after the receiver stopped, want offline", state)
		}
		time.Sleep(time.Second)
	}
	cancel()
	if err := <-runErr; err != nil {
		t.Fatalf("ingest: %v", err)
	}
}

func waitReady(t *testing.T, url string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		resp, err := http.Get(url)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("/readyz not ready: %v %v", resp, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// parseMap reads "name=map[feed:n feed:n]" from the simulator's summary line.
func parseMap(t *testing.T, out, name string) map[string]int {
	t.Helper()
	m := regexp.MustCompile(name + `=map\[([^\]]*)\]`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("simulator output lacks %s=map[...]:\n%s", name, out)
	}
	res := map[string]int{}
	for _, kv := range strings.Fields(m[1]) {
		i := strings.LastIndex(kv, ":")
		n, err := strconv.Atoi(kv[i+1:])
		if err != nil {
			t.Fatal(fmt.Errorf("parse %q: %w", kv, err))
		}
		res[kv[:i]] = n
	}
	return res
}

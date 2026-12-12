package store

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/squelch/squelch/packages/edgekit/devpki"
)

// TestPG runs against a migrated and seeded database (make dev migrate seed):
// INGEST_TEST_DATABASE_URL=postgres://squelch:squelch@localhost:55432/squelch?sslmode=disable
func TestPG(t *testing.T) {
	url := os.Getenv("INGEST_TEST_DATABASE_URL")
	if url == "" || testing.Short() {
		t.Skip("INGEST_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pg, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()

	const feed = "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b" // SFO Tower (seed)
	rc, err := pg.ReceiverByFingerprint(ctx, devpki.Receiver("ksfo-sim-01").Fingerprint())
	if err != nil || rc.ID != devpki.Receivers["ksfo-sim-01"] || rc.Status != "active" {
		t.Fatalf("receiver = %+v, %v (seed fingerprints must match devpki)", rc, err)
	}
	if _, err := pg.ReceiverByFingerprint(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown fingerprint: %v", err)
	}
	feeds, err := pg.Feeds(ctx, rc.ID)
	if err != nil || len(feeds) == 0 {
		t.Fatalf("feeds: %v %v", feeds, err)
	}

	// Far-future times keep the test away from real data.
	base := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli() + time.Now().UnixNano()%1_000_000*1000
	t.Cleanup(func() {
		_, _ = pg.pool.Exec(context.Background(), `DELETE FROM transmission WHERE feed_id = $1 AND start_ts >= '2099-01-01'`, feed)
	})
	tx := Transmission{ID: "test" + time.Now().Format("150405.000000"), FeedID: feed, StartMs: base, EndMs: base + 2000,
		ClockOffsetMs: 30, Frames: 100, AudioURI: "s3://b/k", TraceID: "t", Source: "backfill"}
	if ok, err := pg.InsertTransmission(ctx, tx); !ok || err != nil {
		t.Fatalf("insert: %v %v", ok, err)
	}
	if ok, err := pg.InsertTransmission(ctx, tx); ok || err != nil {
		t.Fatalf("duplicate insert: %v %v, want false nil", ok, err)
	}
	// Coverage is in receiver time (stored + offset).
	cov, err := pg.Coverage(ctx, feed, base, base+10_000)
	if err != nil || len(cov) != 1 || cov[0].From != base+30 || cov[0].To != base+2030 {
		t.Fatalf("coverage = %+v %v", cov, err)
	}
	if cov, _ := pg.Coverage(ctx, feed, base+5000, base+10_000); len(cov) != 0 {
		t.Fatalf("non-overlapping coverage = %+v", cov)
	}

	duty, snr := 0.4, 12.5
	if err := pg.UpsertFeedStatus(ctx, FeedStatus{FeedID: feed, State: "live", LastPacketAt: time.Now(), SquelchDuty: &duty, SNRDB: &snr}); err != nil {
		t.Fatal(err)
	}
	if err := pg.UpsertFeedStatus(ctx, FeedStatus{FeedID: feed, State: "offline"}); err != nil {
		t.Fatal(err)
	}
	var state string
	var gotDuty *float32
	if err := pg.pool.QueryRow(ctx, `SELECT state, squelch_duty FROM feed_status WHERE feed_id = $1`, feed).Scan(&state, &gotDuty); err != nil {
		t.Fatal(err)
	}
	if state != "offline" || gotDuty == nil || *gotDuty != 0.4 {
		t.Fatalf("feed_status = %s %v (last values must be kept)", state, gotDuty)
	}
	if err := pg.TouchReceiver(ctx, rc.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.BlockedICAO(ctx); err != nil {
		t.Fatal(err)
	}
}

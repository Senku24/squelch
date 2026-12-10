package store

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/squelch/squelch/services/fusion/internal/track"
)

// Tests against a migrated Postgres (make dev / make e2e-stack):
// FUSION_TEST_DATABASE_URL=postgres://squelch:squelch@localhost:55432/squelch?sslmode=disable
func open(t *testing.T) *PG {
	t.Helper()
	url := os.Getenv("FUSION_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("FUSION_TEST_DATABASE_URL not set")
	}
	pg, err := Open(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	return pg
}

func p[T any](v T) *T { return &v }

// Test aircraft use the f0xxxx range, which the simulator and seed never use.
func cleanup(t *testing.T, pg *PG, icao ...string) {
	t.Helper()
	ctx := context.Background()
	del := func() {
		_, _ = pg.Pool.Exec(ctx, `DELETE FROM aircraft_position WHERE icao24 = ANY($1)`, icao)
		_, _ = pg.Pool.Exec(ctx, `DELETE FROM blocked_aircraft WHERE icao24 = ANY($1) OR registration LIKE 'N0TST%'`, icao)
		_, _ = pg.Pool.Exec(ctx, `DELETE FROM aircraft WHERE icao24 = ANY($1)`, icao)
	}
	del()
	t.Cleanup(del)
}

func TestInsertPositionsIdempotent(t *testing.T) {
	pg := open(t)
	ctx := context.Background()
	cleanup(t, pg, "f00001")
	ts := time.Now().UTC().Truncate(time.Second)
	rows := []track.Fused{
		{Icao24: "f00001", Ts: ts, Lat: 37.6, Lon: -122.3, AltFt: p(1200), GsKt: p(140.5), TrackDeg: p(284.0),
			VrateFpm: p(-700), Squawk: p("4521"), Callsign: p("TST1"), Phase: track.Approach, Source: track.SourceOwn},
		{Icao24: "f00001", Ts: ts.Add(time.Second), Lat: 37.61, Lon: -122.31, OnGround: true, Phase: track.Ground, Source: track.SourceADSBLol},
	}
	n, err := pg.InsertPositions(ctx, rows)
	if err != nil || n != 2 {
		t.Fatalf("insert: %d %v", n, err)
	}
	if n, err = pg.InsertPositions(ctx, rows); err != nil || n != 0 {
		t.Fatalf("replay inserted %d (%v)", n, err)
	}
	var phase, src string
	var alt *int
	if err := pg.Pool.QueryRow(ctx, `SELECT phase, source, alt_ft FROM aircraft_position WHERE icao24='f00001' AND ts=$1`, ts).
		Scan(&phase, &src, &alt); err != nil || phase != "approach" || src != "own" || alt == nil || *alt != 1200 {
		t.Fatalf("row: %s %s %v %v", phase, src, alt, err)
	}
}

func TestBlockListPurgeAndRegistry(t *testing.T) {
	pg := open(t)
	ctx := context.Background()
	cleanup(t, pg, "f00002", "f00003")
	if changed, err := pg.CompleteAircraft(ctx, "f00003", AircraftInfo{Registration: p("N0TST3")}); err != nil || !changed {
		t.Fatalf("complete: %v %v", changed, err)
	}
	if changed, _ := pg.CompleteAircraft(ctx, "f00003", AircraftInfo{Registration: p("N0OTHER"), TypeCode: p("C172")}); !changed {
		t.Fatal("missing type not filled")
	}
	a, ok, err := pg.Aircraft(ctx, "f00003")
	if err != nil || !ok || *a.Registration != "N0TST3" || *a.TypeCode != "C172" {
		t.Fatalf("registry overwrote or missed: %+v %v", a, err)
	}
	if changed, _ := pg.CompleteAircraft(ctx, "f00003", AircraftInfo{TypeCode: p("B738")}); changed {
		t.Fatal("complete rewrote a full row")
	}
	ts := time.Now().UTC().Truncate(time.Second)
	if _, err := pg.InsertPositions(ctx, []track.Fused{
		{Icao24: "f00002", Ts: ts, Lat: 1, Lon: 1, Phase: track.Cruise, Source: track.SourceOwn},
		{Icao24: "f00003", Ts: ts, Lat: 1, Lon: 1, Phase: track.Cruise, Source: track.SourceOwn},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.Pool.Exec(ctx, `INSERT INTO blocked_aircraft (id, icao24, source) VALUES (gen_random_uuid(), 'f00002', 'owner_request')`); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.Pool.Exec(ctx, `INSERT INTO blocked_aircraft (id, registration, source) VALUES (gen_random_uuid(), 'N0TST3', 'privacy_request')`); err != nil {
		t.Fatal(err)
	}
	icao, reg, err := pg.BlockList(ctx)
	if err != nil || !icao["f00002"] || !icao["f00003"] || !reg["N0TST3"] || !icao["a81c3e"] {
		t.Fatalf("block list: f00002=%v f00003(by registration)=%v reg=%v seed=%v err=%v",
			icao["f00002"], icao["f00003"], reg["N0TST3"], icao["a81c3e"], err)
	}
	n, err := pg.PurgePositions(ctx, []string{"f00002", "f00003"})
	if err != nil || n != 2 {
		t.Fatalf("purge: %d %v", n, err)
	}
}

func TestImportLADD(t *testing.T) {
	pg := open(t)
	ctx := context.Background()
	cleanup(t, pg, "f00004", "f00005")
	// Current LADD rows (the dev seed's) must survive this test.
	rows, err := pg.Pool.Query(ctx, `SELECT coalesce(icao24, ''), coalesce(registration, '') FROM blocked_aircraft WHERE source = 'ladd'`)
	if err != nil {
		t.Fatal(err)
	}
	var orig []LADDEntry
	for rows.Next() {
		var e LADDEntry
		if err := rows.Scan(&e.Icao24, &e.Registration); err != nil {
			t.Fatal(err)
		}
		orig = append(orig, e)
	}
	rows.Close()
	t.Cleanup(func() {
		if len(orig) > 0 {
			_, _, _ = pg.ImportLADD(context.Background(), orig, 0)
		}
	})
	if _, err := pg.Pool.Exec(ctx, `INSERT INTO blocked_aircraft (id, icao24, source) VALUES (gen_random_uuid(), 'f00005', 'owner_request')`); err != nil {
		t.Fatal(err)
	}
	next := append(slices.Clone(orig), LADDEntry{Icao24: "f00004"}, LADDEntry{Registration: "N0TST4"})
	added, removed, err := pg.ImportLADD(ctx, next, 0.9)
	if err != nil || added != 2 || removed != 0 {
		t.Fatalf("import: +%d -%d %v", added, removed, err)
	}
	if _, _, err := pg.ImportLADD(ctx, next[len(next)-1:], 0.9); !errors.Is(err, ErrShrink) {
		t.Fatalf("shrinking import accepted: %v", err)
	}
	if len(orig) > 0 {
		if _, removed, err = pg.ImportLADD(ctx, orig, 0); err != nil || removed != 2 {
			t.Fatalf("restore: -%d %v", removed, err)
		}
	}
	var owner int
	_ = pg.Pool.QueryRow(ctx, `SELECT count(*) FROM blocked_aircraft WHERE icao24 = 'f00005'`).Scan(&owner)
	if owner != 1 {
		t.Fatal("LADD import touched an owner request")
	}
}

func TestTryLockIsExclusive(t *testing.T) {
	pg := open(t)
	ctx := context.Background()
	const key = int64(0x5371000799ff)
	release, _, ok, err := pg.TryLock(ctx, key)
	if err != nil || !ok {
		t.Fatalf("first lock: %v %v", ok, err)
	}
	if r2, _, ok2, _ := pg.TryLock(ctx, key); ok2 {
		r2()
		t.Fatal("second holder got the lock")
	}
	release()
	r3, _, ok3, err := pg.TryLock(ctx, key)
	if err != nil || !ok3 {
		t.Fatalf("lock after release: %v %v", ok3, err)
	}
	r3()
}

func TestAirports(t *testing.T) {
	pg := open(t)
	a, err := pg.Airports(context.Background())
	if err != nil || !slices.ContainsFunc(a, func(x track.Airport) bool { return x.ICAO == "KSFO" && x.ElevationFt == 13 }) {
		t.Fatalf("airports: %v %v", a, err)
	}
}

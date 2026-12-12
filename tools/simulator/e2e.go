package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/squelch/squelch/packages/edgekit/devpki"
	"github.com/squelch/squelch/packages/edgekit/proto"
	"github.com/squelch/squelch/packages/edgekit/sink"
	"github.com/squelch/squelch/tools/simulator/internal/edgesim"
	"github.com/squelch/squelch/tools/simulator/internal/render"
	"github.com/squelch/squelch/tools/simulator/internal/scenario"
)

type e2eResult struct {
	Scenario string        `json:"scenario"`
	Pass     bool          `json:"pass"`
	Failures []string      `json:"failures,omitempty"`
	Stats    edgesim.Stats `json:"stats"`
	Report   sink.Report   `json:"report"`
	Wall     string        `json:"wall"`
}

// allowedFingerprints maps every dev receiver certificate to its receiver id.
func allowedFingerprints() map[string]string {
	m := map[string]string{}
	for site, id := range devpki.Receivers {
		m[devpki.Receiver(site).Fingerprint()] = id
	}
	return m
}

// runE2E plays each scenario against its own reference sink and checks that everything sent
// arrived, the protocol was followed and the scenario's expectations hold.
func runE2E(ctx context.Context, paths []string, r *render.Renderer, speed float64, enc proto.Encoding, reportDir string, logf func(string, ...any)) error {
	results := make([]e2eResult, len(paths))
	var wg sync.WaitGroup
	for i, path := range paths {
		wg.Add(1)
		go func(i int, path string) {
			defer wg.Done()
			results[i] = runOne(ctx, path, r, speed, enc, logf)
		}(i, path)
	}
	wg.Wait()

	failed := 0
	fmt.Printf("\n%-28s %-5s %9s %8s %8s %6s %6s %9s\n", "scenario", "", "duration", "frames", "buffered", "tx", "aircr", "wall")
	for _, res := range results {
		status := "PASS"
		if !res.Pass {
			status = "FAIL"
			failed++
		}
		frames, buffered, tx := 0, 0, 0
		for _, n := range res.Stats.LiveFrames {
			frames += n
		}
		for _, n := range res.Stats.BufferedFrames {
			buffered += n
		}
		for _, n := range res.Stats.LiveCloses {
			tx += n
		}
		fmt.Printf("%-28s %-5s %8.0fs %8d %8d %6d %6d %9s\n", res.Scenario, status, float64(res.Stats.ReachedMs)/1000, frames, buffered, tx, len(res.Report.Aircraft()), res.Wall)
		for _, f := range res.Failures {
			fmt.Printf("    - %s\n", f)
		}
		if reportDir != "" {
			_ = os.MkdirAll(reportDir, 0o755)
			b, _ := json.MarshalIndent(res, "", "  ")
			_ = os.WriteFile(filepath.Join(reportDir, res.Scenario+".json"), b, 0o644)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d scenarios failed", failed, len(results))
	}
	fmt.Printf("\nall %d scenarios streamed their full length (tts engine: %s, speed %.0fx, %s)\n", len(results), r.Engine.Name(), speed, enc)
	return nil
}

func runOne(ctx context.Context, path string, r *render.Renderer, speed float64, enc proto.Encoding, logf func(string, ...any)) (res e2eResult) {
	res.Scenario = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	fail := func(format string, args ...any) { res.Failures = append(res.Failures, fmt.Sprintf(format, args...)) }
	began := time.Now()
	defer func() {
		res.Wall = time.Since(began).Round(100 * time.Millisecond).String()
		res.Pass = len(res.Failures) == 0
	}()

	p, err := prepare(ctx, path, r)
	if err != nil {
		fail("%v", err)
		return res
	}
	srv, err := sink.Start(sink.Config{AllowedFingerprints: allowedFingerprints(), Logf: logf})
	if err != nil {
		fail("sink: %v", err)
		return res
	}
	defer srv.Close()

	stats, err := edgesim.Run(ctx, p.S, p.TL, edgesim.Options{URL: srv.URL(), Encoding: enc, Speed: speed, Logf: logf})
	res.Stats = stats
	if err != nil {
		fail("run: %v", err)
	}
	// Wait for the sink to finish reading every session.
	deadline := time.Now().Add(15 * time.Second)
	for {
		rep := srv.Report()
		done := len(rep.Sessions) > 0
		for _, s := range rep.Sessions {
			done = done && s.Disconnected != nil
		}
		if done || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	rep := srv.Report()
	res.Report = rep
	verify(p.S, stats, rep, fail)
	return res
}

func verify(s *scenario.Scenario, st edgesim.Stats, rep sink.Report, fail func(string, ...any)) {
	for _, v := range rep.Violations() {
		fail("protocol violation: %s", v)
	}
	if want := int64(s.DurationS * 1000); st.ReachedMs != want {
		fail("streamed %d ms of %d ms", st.ReachedMs, want)
	}

	// Completeness: everything sent live arrived; backfill covers everything buffered.
	buffered := 0
	for _, f := range s.Feeds {
		got := rep.Feed(f.ID)
		if got.AudioFrames != st.LiveFrames[f.ID] {
			fail("%s: sink received %d audio frames, simulator sent %d", f.Label, got.AudioFrames, st.LiveFrames[f.ID])
		}
		if len(got.Transmissions) != st.LiveCloses[f.ID] {
			fail("%s: sink closed %d transmissions, simulator sent %d carrier_close", f.Label, len(got.Transmissions), st.LiveCloses[f.ID])
		}
		buffered += st.BufferedFrames[f.ID]
	}
	sessions := len(rep.Sessions)
	totalFrames := 0
	for _, sess := range rep.Sessions {
		totalFrames += sess.Frames["adsb"]
	}
	if totalFrames != st.ADSBFrames {
		fail("adsb frames: sink %d, simulator %d", totalFrames, st.ADSBFrames)
	}
	for _, e := range st.BackfillErrors {
		fail("backfill: %s", e)
	}
	verified, packets := 0, 0
	for _, b := range rep.Backfills {
		if !b.Verified {
			fail("backfill %s on %s not verified (uploaded=%v done=%v %s)", b.UploadID, b.FeedID, b.Uploaded, b.Done, b.Error)
		}
		if b.Verified {
			verified++
			packets += b.Packets
		}
	}
	if packets != st.BackfillPackets {
		fail("backfill packets: sink parsed %d, simulator uploaded %d", packets, st.BackfillPackets)
	}
	if packets < buffered {
		fail("backfill carried %d frames but %d were captured offline", packets, buffered)
	}
	// Exactness: live and backfill together hold every encoded frame once, and no frame twice.
	for _, f := range s.Feeds {
		live, filled := rep.FeedFrames(f.ID)
		overlap := 0
		for seq := range filled {
			if _, ok := live[seq]; ok {
				overlap++
			}
		}
		want := st.LiveFrames[f.ID] + st.BufferedFrames[f.ID]
		if got := len(live) + len(filled) - overlap; got != want || overlap != 0 {
			fail("%s: cloud holds %d distinct frames (%d live, %d backfilled, %d both), simulator encoded %d", f.Label, got, len(live), len(filled), overlap, want)
		}
	}

	// Scenario expectations.
	e := s.Expect
	wantSessions := e.Sessions
	if wantSessions == 0 {
		wantSessions = 1
		for _, f := range s.Faults {
			if f.Kind == scenario.FaultDrop {
				wantSessions++
			}
		}
	}
	if sessions != wantSessions || st.Sessions != wantSessions {
		fail("sessions: sink %d, simulator %d, want %d", sessions, st.Sessions, wantSessions)
	}
	forced, stuck, closes := 0, false, 0
	for _, f := range s.Feeds {
		fs := rep.Feed(f.ID)
		forced += fs.ForcedResquelch
		stuck = stuck || fs.StuckReported
		closes += len(fs.Transmissions)
	}
	if forced != e.ForcedResquelch {
		fail("forced re-squelch: got %d, want %d", forced, e.ForcedResquelch)
	}
	if stuck != e.StuckReported {
		fail("stuck_squelch in health: got %v, want %v", stuck, e.StuckReported)
	}
	if verified < e.MinBackfills {
		fail("verified backfills: got %d, want >= %d", verified, e.MinBackfills)
	}
	if closes < e.MinTransmissions {
		fail("transmissions received live: got %d, want >= %d", closes, e.MinTransmissions)
	}
	aircraft := rep.Aircraft()
	if e.Aircraft != 0 && len(aircraft) != e.Aircraft {
		fail("aircraft seen: got %d, want %d", len(aircraft), e.Aircraft)
	}
	seen := map[string]bool{}
	for _, a := range aircraft {
		for _, sq := range a.Squawks {
			seen[sq] = true
		}
	}
	for _, sq := range e.Squawks {
		if !seen[sq] {
			have := make([]string, 0, len(seen))
			for k := range seen {
				have = append(have, k)
			}
			sort.Strings(have)
			fail("squawk %s never seen (saw %v)", sq, have)
		}
	}
}

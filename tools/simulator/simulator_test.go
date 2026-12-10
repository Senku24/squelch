package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/squelch/squelch/packages/edgekit/proto"
	"github.com/squelch/squelch/packages/edgekit/sink"
	"github.com/squelch/squelch/tools/simulator/internal/edgesim"
	"github.com/squelch/squelch/tools/simulator/internal/render"
	"github.com/squelch/squelch/tools/simulator/internal/scenario"
	"github.com/squelch/squelch/tools/simulator/internal/timeline"
)

func renderer(t *testing.T) *render.Renderer {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	r, err := render.New("synth", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestScenariosValidateAndRender(t *testing.T) {
	r := renderer(t)
	paths, err := scenarioPaths(nil)
	if err != nil {
		t.Fatal(err)
	}
	required := []string{"normal_tower", "handoff_approach_to_tower", "mayday_bird_strike", "stuck_squelch", "receiver_drop", "go_around"}
	for _, want := range required {
		found := false
		for _, p := range paths {
			found = found || strings.HasSuffix(p, want+".yaml")
		}
		if !found {
			t.Errorf("required scenario %s.yaml missing", want)
		}
	}
	for _, p := range paths {
		if _, err := prepare(context.Background(), p, r); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
}

func TestEndToEndWithFaults(t *testing.T) {
	r := renderer(t)
	for _, enc := range []proto.Encoding{proto.CBOR, proto.JSON} {
		t.Run(enc.String(), func(t *testing.T) {
			res := runOne(context.Background(), "testdata/mini_faults.yaml", r, 40, enc, t.Logf)
			if !res.Pass {
				t.Fatalf("failures: %v", res.Failures)
			}
		})
	}
}

func TestResquelchCommandEndsStuckCarrier(t *testing.T) {
	r := renderer(t)
	p, err := prepare(context.Background(), "testdata/mini_faults.yaml", r)
	if err != nil {
		t.Fatal(err)
	}
	p.S.Faults = p.S.Faults[:1] // keep the stuck carrier, drop the uplink fault
	srv, err := sink.Start(sink.Config{AllowedFingerprints: allowedFingerprints()})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	const speed = 20.0 // stuck carrier: scenario 20 s..80 s = wall 1.0 s..4.0 s
	go func() {
		time.Sleep(1600 * time.Millisecond)
		if err := srv.SendCommand(p.S.ReceiverID(), proto.Command{Name: proto.CommandResquelch, FeedID: p.S.Feeds[0].ID}); err != nil {
			t.Errorf("command: %v", err)
		}
	}()
	st, err := edgesim.Run(context.Background(), p.S, p.TL, edgesim.Options{URL: srv.URL(), Speed: speed})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	rep := srv.Report()
	if v := rep.Violations(); len(v) > 0 {
		t.Fatalf("violations: %v", v)
	}
	tower := rep.Feed(p.S.Feeds[0].ID)
	reasons := map[string]int{}
	for _, tx := range tower.Transmissions {
		reasons[tx.Reason]++
	}
	if st.Resquelched != 1 || reasons[proto.CloseCommand] != 1 || tower.ForcedResquelch != 0 || !tower.StuckReported {
		t.Fatalf("resquelched=%d reasons=%v forced=%d stuck=%v", st.Resquelched, reasons, tower.ForcedResquelch, tower.StuckReported)
	}
}

func TestVerifyCatchesLostFrames(t *testing.T) {
	r := renderer(t)
	p, err := prepare(context.Background(), "testdata/mini_faults.yaml", r)
	if err != nil {
		t.Fatal(err)
	}
	st := edgesim.Stats{LiveFrames: map[string]int{p.S.Feeds[0].ID: 10}, ReachedMs: 100000}
	var failures []string
	verify(p.S, st, sink.Report{}, func(f string, a ...any) { failures = append(failures, f) })
	if len(failures) == 0 {
		t.Fatal("verify accepted a report missing every frame")
	}
}

// A recorded file replays like a TTS call, with and without the radio chain.
func TestRecordedAudioTransmission(t *testing.T) {
	r := renderer(t)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "rec"), 0o755); err != nil {
		t.Fatal(err)
	}
	wav := filepath.Join(dir, "rec", "call.wav")
	if out, err := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi",
		"-i", "sine=frequency=700:duration=2:sample_rate=44100", wav).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v: %s", err, out)
	}
	yaml := `name: recorded
description: recorded-audio transmissions
duration_s: 20
receiver: ksfo-sim-01
airport: KSFO
feeds:
  - { id: 0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b, label: SFO Tower, frequency_khz: 120500 }
transmissions:
  - { at: 2, feed: SFO Tower, speaker: atc, callsign: UAL574, audio: rec/call.wav, text: "United five seventy four, contact ground." }
  - { at: 8, feed: SFO Tower, speaker: pilot, callsign: UAL574, audio: rec/call.wav, audio_raw: true }
aircraft:
  - icao24: a4c2f1
    callsign: UAL574
    track:
      - { t: 0,  lat: 37.60, lon: -122.33, alt_ft: 500, gs_kt: 140 }
      - { t: 20, lat: 37.62, lon: -122.38, alt_ft: 13,  gs_kt: 10, on_ground: true }
expect:
  min_transmissions: 2
`
	path := filepath.Join(dir, "recorded.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := prepare(context.Background(), path, r)
	if err != nil {
		t.Fatal(err)
	}
	for i, a := range p.Audio {
		// 2 s of audio; the radio chain adds a 150 ms key-up and a 250 ms tail.
		if got := float64(len(a.PCM)) / render.SampleRate; got < 1.9 || got > 2.6 {
			t.Errorf("transmission %d: %.2fs of audio, want about 2s", i, got)
		}
	}
	if res := runOne(context.Background(), path, r, 20, proto.CBOR, t.Logf); !res.Pass {
		t.Fatalf("failures: %v", res.Failures)
	}

	// Paths may not escape the scenario directory.
	bad := strings.Replace(yaml, "audio: rec/call.wav, text", "audio: ../call.wav, text", 1)
	if err := os.WriteFile(path, []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := prepare(context.Background(), path, r); err == nil || !strings.Contains(err.Error(), "relative path") {
		t.Fatalf("want a path error, got %v", err)
	}
}

// Latency beeps go out on the chosen feed between scenario carriers, are logged with their air
// time and code their index in frequency, and the cloud sees well-formed carriers.
func TestBeepInjection(t *testing.T) {
	r := renderer(t)
	p, err := prepare(context.Background(), "testdata/mini_faults.yaml", r)
	if err != nil {
		t.Fatal(err)
	}
	p.S.Faults = nil // no drop and no stuck carrier: every beep goes out live
	if p.TL, err = timeline.Build(p.S, p.Audio, p.Carrier); err != nil {
		t.Fatal(err)
	}
	b, closeLog, err := beepConfig(context.Background(), r, p.S, 5*time.Second, "SFO Ground", "")
	if err != nil {
		t.Fatal(err)
	}
	defer closeLog()
	var log bytes.Buffer
	b.Log = &log
	srv, err := sink.Start(sink.Config{AllowedFingerprints: allowedFingerprints()})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	start := time.Now().UnixMilli()
	st, err := edgesim.Run(context.Background(), p.S, p.TL, edgesim.Options{URL: srv.URL(), Speed: 50, Beeps: b})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if v := srv.Report().Violations(); len(v) > 0 {
		t.Fatalf("violations: %v", v)
	}

	var recs []edgesim.BeepRecord
	dec := json.NewDecoder(&log)
	for dec.More() {
		var rec edgesim.BeepRecord
		if err := dec.Decode(&rec); err != nil {
			t.Fatal(err)
		}
		recs = append(recs, rec)
	}
	// 100 s scenario, 19 slots; slots that collide with the three Ground calls are moved or skipped.
	if len(recs) < 14 || len(recs) != st.Beeps {
		t.Fatalf("%d beeps logged, %d counted", len(recs), st.Beeps)
	}
	ground, _ := p.S.FeedByLabel("SFO Ground")
	var busy [][2]int64
	for _, tr := range p.TL.Truth {
		if tr.FeedID == ground.ID {
			busy = append(busy, [2]int64{start + tr.StartMs, start + tr.EndMs})
		}
	}
	for k, rec := range recs {
		if rec.I != k || rec.FeedID != ground.ID || rec.FreqHz != edgesim.BeepHz(k) || rec.SentWallMs == 0 {
			t.Fatalf("beep %d: bad record %+v", k, rec)
		}
		for _, iv := range busy { // air time is scenario time; allow 100 ms of start skew
			if rec.AirMs+320 > iv[0]-100 && rec.AirMs < iv[1]+100 {
				t.Errorf("beep %d at %d overlaps a Ground call %v", k, rec.AirMs, iv)
			}
		}
	}
	if got, want := st.LiveOpens[ground.ID], 3+len(recs); got != want {
		t.Errorf("Ground carriers: %d, want %d", got, want)
	}
}

// --beep-feed takes a feed id or a label; empty means the first feed.
func TestBeepFeedResolution(t *testing.T) {
	s, err := scenario.Load("testdata/mini_faults.yaml")
	if err != nil {
		t.Fatal(err)
	}
	ground, ok := s.FeedByLabel("SFO Ground")
	if !ok {
		t.Fatal("no SFO Ground feed in testdata")
	}
	for _, ref := range []string{ground.ID, "SFO Ground"} {
		f, err := beepFeed(s, ref)
		if err != nil || f.ID != ground.ID {
			t.Errorf("beepFeed(%q) = %v, %v; want %s", ref, f.ID, err, ground.ID)
		}
	}
	if f, err := beepFeed(s, ""); err != nil || f.ID != s.Feeds[0].ID {
		t.Errorf("default feed = %v, %v; want %s", f.ID, err, s.Feeds[0].ID)
	}
	if _, err := beepFeed(s, "nope"); err == nil {
		t.Error("unknown feed accepted")
	}
}

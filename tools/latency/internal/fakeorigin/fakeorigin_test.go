package fakeorigin

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/squelch/squelch/packages/edgekit/opus"
	"github.com/squelch/squelch/tools/latency/internal/beeps"
	"github.com/squelch/squelch/tools/latency/internal/fmp4"
	"github.com/squelch/squelch/tools/latency/internal/goertzel"
	"github.com/squelch/squelch/tools/latency/internal/hls"
)

func newOrigin(t *testing.T, now func() time.Time, base time.Time) (*Origin, string) {
	t.Helper()
	if _, err := opus.NewEncoder(); err != nil {
		t.Skipf("libopus unavailable: %v", err)
	}
	o, err := New(Config{FeedID: "f", Base: base, BeepEvery: 2 * time.Second, MediaDelay: 300 * time.Millisecond,
		Publish: 200 * time.Millisecond, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(o)
	t.Cleanup(srv.Close)
	return o, srv.URL + "/v1/live/f/rt/tok/"
}

func get(t *testing.T, u string) (int, []byte) {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func TestPlaylistShape(t *testing.T) {
	// Frozen clock: 1765360011.700 → newest part published by .700 − .200 is the one ending .400.
	now := time.UnixMilli(1765360011700)
	_, base := newOrigin(t, func() time.Time { return now }, time.UnixMilli(1765360000000))
	code, b := get(t, base+"opus.m3u8")
	if code != 200 {
		t.Fatalf("HTTP %d", code)
	}
	pl, err := hls.Parse(string(b))
	if err != nil {
		t.Fatal(err)
	}
	parts := pl.Parts()
	lastP := parts[len(parts)-1]
	// The newest part covers [..11.000, ..11.400): segment 882680005, index 2.
	if lastP.MSN != 882680005 || pl.PartHoldBack != 1200*time.Millisecond || !pl.CanBlockReload {
		t.Fatalf("playlist:\n%s", b)
	}
	if lastP.Index != 2 || pl.PreloadHint != "opus/882680005.3.m4s" || pl.MapURI != "opus/init.mp4" {
		t.Fatalf("last part %+v hint %q", lastP, pl.PreloadHint)
	}
	if code, _ := get(t, base+"opus/882680005.4.m4s"); code != http.StatusNotFound {
		t.Errorf("part beyond the hint: HTTP %d, want 404", code)
	}
	if code, _ := get(t, base+"opus/882679990.0.m4s"); code != http.StatusNotFound {
		t.Errorf("part before the base: HTTP %d, want 404", code)
	}
	if code, b := get(t, base+"master.m3u8"); code != 200 || !hls.IsMaster(string(b)) {
		t.Errorf("master: HTTP %d %s", code, b)
	}
}

// Beep i's first frame sits at air + MediaDelay; decoding the part finds it there.
func TestBeepsAtKnownMediaTime(t *testing.T) {
	now := time.UnixMilli(1765360011700)
	o, base := newOrigin(t, func() time.Time { return now }, time.UnixMilli(1765360000000))
	_, ib := get(t, base+"opus/init.mp4")
	in, err := fmp4.ParseInit(ib)
	if err != nil || in.Codec != "Opus" {
		t.Fatalf("init %+v %v", in, err)
	}
	// Beep 3 airs at base + 8 s and starts at media base + 8.3 s: segment 882680004 holds it.
	code, sb := get(t, base+"opus/882680004.m4s")
	if code != 200 {
		t.Fatalf("HTTP %d", code)
	}
	samples, err := fmp4.ParseFragments(in, sb)
	if err != nil || len(samples) != 100 {
		t.Fatalf("%d samples, %v", len(samples), err)
	}
	dec, _ := opus.NewDecoder()
	det := goertzel.New(opus.SampleRate, goertzel.BeepFreqs())
	var on []goertzel.Onset
	for _, s := range samples {
		pcm, err := dec.Decode(s.Data)
		if err != nil {
			t.Fatal(err)
		}
		on = append(on, det.Push(time.Duration(s.DTS/48)*time.Millisecond, pcm)...)
	}
	if len(on) != 1 || on[0].FreqHz != 1150 {
		t.Fatalf("onsets %+v", on)
	}
	if d := on[0].Media.Milliseconds() - (o.AirMs(3) + 300); d < 0 || d > 30 {
		t.Errorf("onset %d ms after the beep's first frame", d)
	}
	var log bytes.Buffer
	if err := o.WriteLog(&log, time.UnixMilli(1765360000000), time.UnixMilli(1765360008000)); err != nil {
		t.Fatal(err)
	}
	recs, err := beeps.Read(&log, "f")
	if err != nil || len(recs) != 4 || recs[3].AirMs != 1765360008000 || recs[3].FreqHz != 1150 {
		t.Fatalf("log %+v %v", recs, err)
	}
}

func TestBlockingReloadWaitsForThePart(t *testing.T) {
	_, base := newOrigin(t, time.Now, time.Now().Add(-5*time.Second))
	_, b := get(t, base+"opus.m3u8")
	pl, err := hls.Parse(string(b))
	if err != nil {
		t.Fatal(err)
	}
	msn, idx := pl.NextPart()
	start := time.Now()
	code, b := get(t, base+"opus.m3u8?_HLS_msn="+itoa(msn)+"&_HLS_part="+itoa(int64(idx)))
	waited := time.Since(start)
	if code != 200 || waited > 500*time.Millisecond {
		t.Fatalf("HTTP %d after %v", code, waited)
	}
	if !strings.Contains(string(b), "opus/"+itoa(msn)+"."+itoa(int64(idx))+".m4s") {
		t.Fatalf("blocking reload does not list the part:\n%s", b)
	}
	// The hinted part blocks the same way.
	hinted := pl.PreloadHint
	if code, _ := get(t, base+hinted); code != 200 {
		t.Fatalf("hinted part: HTTP %d", code)
	}
}

func itoa(v int64) string { return strconv.FormatInt(v, 10) }

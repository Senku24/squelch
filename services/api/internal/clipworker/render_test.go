package clipworker

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/squelch/squelch/services/api/internal/store"
)

func tx(start time.Time, dur time.Duration, role string, words ...store.Word) store.Transmission {
	end := start.Add(dur)
	uri := "s3://b/audio/x.ogg"
	return store.Transmission{ID: start.Format("150405"), StartTs: start, EndTs: &end, AudioURI: &uri, SpeakerRole: role,
		Text: "United 574, cleared to land", Words: words, Callsigns: []string{"UAL574"}}
}

func TestLayoutCompressesGaps(t *testing.T) {
	t0 := time.Date(2026, 12, 11, 18, 0, 0, 0, time.UTC)
	open := tx(t0.Add(time.Minute), time.Second, "atc")
	open.EndTs = nil
	placed, total := Layout([]store.Transmission{
		tx(t0, 3*time.Second, "atc"),
		tx(t0.Add(4*time.Second), 2*time.Second, "pilot"), // 1 s gap kept
		tx(t0.Add(90*time.Second), 2*time.Second, "atc"),  // 84 s gap -> 1.5 s
		open, // still open: skipped
	})
	if len(placed) != 3 {
		t.Fatalf("placed %d", len(placed))
	}
	want := []time.Duration{Lead, Lead + 3*time.Second + time.Second, Lead + 3*time.Second + time.Second + 2*time.Second + GapCap}
	for i, p := range placed {
		if p.Offset != want[i] || p.Input != i {
			t.Errorf("placed[%d] offset %v input %d, want %v", i, p.Offset, p.Input, want[i])
		}
	}
	if total != want[2]+2*time.Second+Tail {
		t.Errorf("total %v", total)
	}
	if p, d := Layout(nil); p != nil || d != 0 {
		t.Error("empty layout")
	}
}

func TestBuildASS(t *testing.T) {
	t0 := time.Date(2026, 12, 11, 18, 4, 0, 0, time.UTC)
	priv := tx(t0.Add(5*time.Second), 2*time.Second, "pilot")
	priv.Callsigns = []string{"N617XY"}
	priv.Text = "with you {\\b1} hacked"
	placed, total := Layout([]store.Transmission{
		tx(t0, 2*time.Second, "atc", store.Word{W: "United", T0Ms: 100, T1Ms: 500}, store.Word{W: "574", T0Ms: 600, T1Ms: 1200}),
		priv,
	})
	ass := BuildASS(placed, total, "SFO Tower", t0, "Squelch")
	for _, want := range []string{
		"PlayResX: 1080", "SFO Tower  11 Dec 2026 18:04 UTC", ",Footer,,0,0,0,,Squelch",
		`{\k10}{\kf40}United {\k10}{\kf60}574`, // karaoke from word times
		assPaper, assInk, assCyan,
	} {
		if !strings.Contains(ass, want) {
			t.Errorf("missing %q in\n%s", want, ass)
		}
	}
	if strings.Contains(ass, "N617XY") {
		t.Error("a tail number was used as a label")
	}
	if strings.Contains(ass, `{\b1}`) {
		t.Error("transcript override tags were not neutralised")
	}
	if got := assTime(83*time.Second + 450*time.Millisecond); got != "0:01:23.45" {
		t.Errorf("assTime = %s", got)
	}
}

func TestArgs(t *testing.T) {
	t0 := time.Now()
	placed, total := Layout([]store.Transmission{tx(t0, time.Second, "atc"), tx(t0.Add(2*time.Second), time.Second, "pilot")})
	a := strings.Join(AudioArgs(placed, total, "audio.m4a"), " ")
	for _, want := range []string{"-i in0.ogg -i in1.ogg", "adelay=delays=500:all=1", "amix=inputs=2", "-c:a aac"} {
		if !strings.Contains(a, want) {
			t.Errorf("audio args miss %q: %s", want, a)
		}
	}
	v := strings.Join(VideoArgs(total, "audio.m4a", "captions.ass", "/fonts:x", "video.mp4"), " ")
	if !strings.Contains(v, `ass=captions.ass:fontsdir=/fonts\:x`) || !strings.Contains(v, "color=c=0x1C2440") {
		t.Errorf("video args: %s", v)
	}
}

// TestRenderWithFFmpeg runs the real ffmpeg graphs on synthetic Opus inputs (skipped in -short
// or without ffmpeg).
func TestRenderWithFFmpeg(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	t0 := time.Now()
	placed, total := Layout([]store.Transmission{tx(t0, time.Second, "atc"), tx(t0.Add(3*time.Second), time.Second, "pilot")})
	for i := range placed {
		cmd := exec.Command(ff, "-y", "-loglevel", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=1", "-c:a", "libopus", filepath.Join(dir, "in"+string(rune('0'+i))+".ogg"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("no libopus encoder: %v %s", err, out)
		}
	}
	run := func(args []string) {
		cmd := exec.Command(ff, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg %v: %v\n%s", args, err, out)
		}
	}
	run(AudioArgs(placed, total, "audio.m4a"))
	if err := os.WriteFile(filepath.Join(dir, "captions.ass"), []byte(BuildASS(placed, total, "SFO Tower", t0, "Squelch")), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(ff, "-hide_banner", "-filters")
	if out, _ := cmd.Output(); !strings.Contains(string(out), " ass ") {
		t.Log("ffmpeg without libass: video not checked")
		return
	}
	run(VideoArgs(total, "audio.m4a", "captions.ass", "", "video.mp4"))
	for _, f := range []string{"audio.m4a", "video.mp4"} {
		if fi, err := os.Stat(filepath.Join(dir, f)); err != nil || fi.Size() == 0 {
			t.Fatalf("%s not rendered: %v", f, err)
		}
	}
}

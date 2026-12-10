package fmp4

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	in, err := ParseInit(OpusInit(16000, 312))
	if err != nil {
		t.Fatal(err)
	}
	want := Init{TrackID: 1, Timescale: 48000, Codec: "Opus", Channels: 1, SampleRate: 16000, PreSkip: 312, DefaultSampleDuration: 960}
	if *in != want {
		t.Fatalf("init = %+v, want %+v", *in, want)
	}
	pk := [][]byte{{1, 2, 3}, {4}, {5, 6}}
	base := uint64(1765360000000) * 48 // unix ms in 48 kHz ticks needs 64-bit tfdt
	part := append(Fragment(7, base, 960, pk[:2]), Fragment(8, base+1920, 960, pk[2:])...)
	got, err := ParseFragments(in, part)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("%d samples, want 3", len(got))
	}
	for i, s := range got {
		if s.DTS != int64(base)+int64(i)*960 || s.Duration != 960 || !bytes.Equal(s.Data, pk[i]) {
			t.Errorf("sample %d = %+v", i, s)
		}
	}
}

func TestRejectsCorruptInput(t *testing.T) {
	in, _ := ParseInit(OpusInit(16000, 0))
	frag := Fragment(1, 0, 960, [][]byte{{1, 2, 3, 4}})
	for name, b := range map[string][]byte{
		"truncated":     frag[:len(frag)-2],
		"short header":  frag[:5],
		"no mdat":       frag[:len(frag)-12],
		"oversized box": append([]byte{0xff, 0xff, 0xff, 0xff}, frag[4:]...),
	} {
		if _, err := ParseFragments(in, b); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := ParseInit([]byte("\x00\x00\x00\x08ftyp")); err == nil {
		t.Error("init without moov: no error")
	}
}

// An fMP4 from an independent muxer (ffmpeg's mp4 muxer with libopus) parses to contiguous
// 20 ms samples.
func TestFFmpegOpusFragments(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	out := filepath.Join(t.TempDir(), "a.mp4")
	cmd := exec.Command(ff, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "sine=frequency=1000:duration=2:sample_rate=48000",
		"-ac", "1", "-c:a", "libopus", "-b:a", "24k", "-frame_duration", "20", "-f", "mp4",
		"-movflags", "frag_keyframe+empty_moov+default_base_moof", "-frag_duration", "400000", out)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("ffmpeg without libopus mp4 support: %v: %s", err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	in, err := ParseInit(b)
	if err != nil {
		t.Fatal(err)
	}
	if in.Codec != "Opus" || in.Timescale != 48000 || in.Channels != 1 {
		t.Fatalf("init = %+v", *in)
	}
	s, err := ParseFragments(in, b)
	if err != nil {
		t.Fatal(err)
	}
	if len(s) < 100 || len(s) > 102 {
		t.Fatalf("%d samples, want about 100", len(s))
	}
	for i := 1; i < len(s); i++ {
		if s[i].DTS != s[i-1].DTS+int64(s[i-1].Duration) || len(s[i].Data) == 0 {
			t.Fatalf("sample %d: dts %d after %d+%d", i, s[i].DTS, s[i-1].DTS, s[i-1].Duration)
		}
	}
	if s[0].Duration != 960 {
		t.Errorf("duration %d, want 960", s[0].Duration)
	}
}

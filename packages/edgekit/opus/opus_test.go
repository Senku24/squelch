//go:build cgo

package opus

import (
	"bytes"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/squelch/squelch/packages/edgekit/oggopus"
)

func TestEncodeProfile(t *testing.T) {
	enc, err := NewEncoder()
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	t.Logf("%s, lookahead %d samples", Version(), enc.Lookahead())

	var packets [][]byte
	total := 0
	pcm := make([]int16, FrameSamples)
	for f := 0; f < 50; f++ { // 1 s of a 1 kHz tone
		for i := range pcm {
			n := f*FrameSamples + i
			pcm[i] = int16(0.4 * math.MaxInt16 * math.Sin(2*math.Pi*1000*float64(n)/SampleRate))
		}
		p, err := enc.Encode(pcm)
		if err != nil {
			t.Fatal(err)
		}
		// TOC byte: 20 ms frames, mono, one frame per packet (code 0).
		if p[0]&0x04 != 0 || p[0]&0x03 != 0 {
			t.Fatalf("toc %08b: want mono, code 0", p[0])
		}
		packets = append(packets, p)
		total += len(p)
	}
	// 24 kbps VBR is ~60 bytes per 20 ms frame on average.
	if avg := total / len(packets); avg < 20 || avg > 120 {
		t.Fatalf("average packet %d bytes, want about 60", avg)
	}
	if _, err := enc.Encode(pcm[:100]); err == nil {
		t.Fatal("short frame accepted")
	}
	if err := enc.Reset(); err != nil {
		t.Fatal(err)
	}

	// The packets decode with a reference decoder (ffmpeg/libopus) to about 1 s of audio.
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed; decode check skipped")
	}
	file, err := oggopus.Encode(packets, 1, oggopus.Head{Channels: 1, PreSkip: uint16(enc.Lookahead() * 3), InputSampleRate: SampleRate})
	if err != nil {
		t.Fatal(err)
	}
	in := filepath.Join(t.TempDir(), "tone.opus")
	if err := os.WriteFile(in, file, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-i", in, "-f", "s16le", "-ar", "16000", "-ac", "1", "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := float64(len(out)/2) / SampleRate; math.Abs(got-1) > 0.05 {
		t.Fatalf("decoded %.3f s, want 1 s", got)
	}
	if bytes.Count(out, []byte{0, 0}) == len(out)/2 {
		t.Fatal("decoded silence")
	}
}

func TestDecodeRoundTrip(t *testing.T) {
	enc, err := NewEncoder()
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	dec, err := NewDecoder()
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	pcm := make([]int16, FrameSamples)
	var inE, outE float64
	for f := 0; f < 50; f++ {
		for i := range pcm {
			n := f*FrameSamples + i
			pcm[i] = int16(0.3 * math.MaxInt16 * math.Sin(2*math.Pi*700*float64(n)/SampleRate))
			inE += float64(pcm[i]) * float64(pcm[i])
		}
		p, err := enc.Encode(pcm)
		if err != nil {
			t.Fatal(err)
		}
		out, err := dec.Decode(p)
		if err != nil {
			t.Fatal(err)
		}
		if len(out) != FrameSamples {
			t.Fatalf("decoded %d samples", len(out))
		}
		for _, v := range out {
			outE += float64(v) * float64(v)
		}
	}
	if r := outE / inE; r < 0.5 || r > 1.5 {
		t.Fatalf("decoded energy ratio %.2f", r)
	}
	plc, err := dec.Decode(nil)
	if err != nil || len(plc) != FrameSamples {
		t.Fatalf("plc: %d samples, %v", len(plc), err)
	}
}

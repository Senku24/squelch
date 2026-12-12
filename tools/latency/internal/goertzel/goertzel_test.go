package goertzel

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

func sine(n int, hz, amp, sr float64, phase int) []int16 {
	out := make([]int16, n)
	for i := range out {
		out[i] = int16(amp * 32767 * math.Sin(2*math.Pi*hz*float64(i+phase)/sr))
	}
	return out
}

func floats(x []int16) []float64 {
	f := make([]float64, len(x))
	for i, v := range x {
		f[i] = float64(v) / 32768
	}
	return f
}

func TestToneSeparatesClasses(t *testing.T) {
	x := floats(sine(320, 1000, 0.25, 16000, 0))
	amp, frac := Tone(x, 16000, 1000)
	if math.Abs(amp-0.25) > 0.005 || frac < 0.99 {
		t.Fatalf("on-frequency: amp %.4f fraction %.3f", amp, frac)
	}
	off := floats(sine(320, 1050, 0.25, 16000, 0)) // between classes 2 and 3
	for _, f := range BeepFreqs() {
		if _, frac := Tone(off, 16000, f); frac > 0.01 {
			t.Errorf("1050 Hz tone leaks %.3f into %v Hz", frac, f)
		}
	}
	if _, frac := Tone(make([]float64, 320), 16000, 1000); frac != 0 {
		t.Errorf("silence fraction %v", frac)
	}
}

func TestDetectorOnset(t *testing.T) {
	const sr = 16000
	d := New(sr, BeepFreqs())
	rng := rand.New(rand.NewPCG(1, 2))
	noise := func(n int) []int16 {
		out := make([]int16, n)
		for i := range out {
			out[i] = int16(rng.NormFloat64() * 300)
		}
		return out
	}
	base := 1765360000 * time.Second
	var stream []int16
	stream = append(stream, noise(16000)...) // 1 s of hiss
	beep := sine(4800, 1150, 0.25, sr, 0)    // class 3, 300 ms at -12 dBFS
	for i, v := range noise(len(beep)) {
		beep[i] += v
	}
	stream = append(stream, beep...)
	stream = append(stream, noise(8000)...)

	var got []Onset
	for p := 0; p < len(stream); p += 320 { // 20 ms packets
		at := base + time.Duration(p)*time.Second/sr
		got = append(got, d.Push(at, stream[p:p+320])...)
	}
	if len(got) != 1 {
		t.Fatalf("onsets: %+v", got)
	}
	o := got[0]
	if o.Class != 3 || o.FreqHz != 1150 || o.Media != base+time.Second || math.Abs(o.LevelDBFS+12) > 1 {
		t.Fatalf("onset %+v", o)
	}
}

func TestDetectorIgnoresShortTonesAndResetsOnGap(t *testing.T) {
	d := New(16000, BeepFreqs())
	short := sine(320*5, 700, 0.25, 16000, 0) // 100 ms: below MinWindows
	if o := d.Push(0, short); len(o) != 0 {
		t.Fatalf("short tone detected: %+v", o)
	}
	// A run interrupted by a media gap starts over.
	part := sine(320*5, 700, 0.25, 16000, 0)
	d.Reset()
	d.Push(0, part)
	if o := d.Push(time.Second, part); len(o) != 0 {
		t.Fatalf("run spanned a gap: %+v", o)
	}
	if o := d.Push(time.Second+100*time.Millisecond, part); len(o) != 1 || o[0].Media != time.Second {
		t.Fatalf("after gap: %+v", o)
	}
}

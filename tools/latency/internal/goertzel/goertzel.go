// Package goertzel detects the latency harness's coded beeps: pure tones at a small set of
// frequencies (tools/simulator: 700 + 150·k Hz, k = 0..7), measured with the Goertzel algorithm
// on consecutive 20 ms windows of decoded PCM.
package goertzel

import (
	"math"
	"time"
)

// Tone measures one frequency in x: the tone's amplitude (full scale = 1) and the fraction of the
// window's energy it holds (1 for a pure sine whose frequency is a multiple of the bin spacing).
func Tone(x []float64, sampleRate, hz float64) (amp, fraction float64) {
	n := float64(len(x))
	if n == 0 {
		return 0, 0
	}
	coeff := 2 * math.Cos(2*math.Pi*hz/sampleRate)
	var s1, s2, energy float64
	for _, v := range x {
		s1, s2 = v+coeff*s1-s2, s1
		energy += v * v
	}
	power := s1*s1 + s2*s2 - coeff*s1*s2 // |X(hz)|²
	amp = 2 * math.Sqrt(math.Max(power, 0)) / n
	if energy > 0 {
		fraction = 2 * power / (n * energy)
	}
	return amp, fraction
}

// Onset is a detected beep.
type Onset struct {
	Class     int           // index into Detector.Freqs
	FreqHz    float64       //
	Media     time.Duration // media time of the first window holding the tone
	LevelDBFS float64       // tone level in that window's run (peak)
}

// quietToPrime is how many consecutive tone-free windows prove the detector is not inside a beep.
// One is not enough: the first decoded frame after a decoder (re)start is codec warm-up.
const quietToPrime = 2

// Detector finds beep onsets in a stream of PCM with media timestamps.
type Detector struct {
	SampleRate  float64
	Freqs       []float64
	Window      int     // samples per analysis window (20 ms at 16 kHz = 320)
	MinFraction float64 // share of window energy the tone must hold
	MinLevel    float64 // minimum tone amplitude (full scale = 1)
	MinWindows  int     // consecutive windows before a run counts as a beep

	buf      []float64
	bufStart time.Duration
	next     time.Duration // expected media time of the next pushed sample; -1 = none
	class    int           // current run's class, -1 = none
	runStart time.Duration
	runLen   int
	misses   int
	peak     float64
	reported bool
	// primed turns true after quietToPrime consecutive tone-free windows since the (re)start.
	// A run that begins before then may have started before the stream did (or inside a gap):
	// its onset is unknown, so it is never reported.
	primed    bool
	quiet     int
	truncated bool
}

// New returns a detector with the harness defaults: 20 ms windows, tone ≥ 60 % of the window
// energy and above -30 dBFS for ≥ 160 ms (8 windows; beeps are 300 ms).
func New(sampleRate float64, freqs []float64) *Detector {
	return &Detector{SampleRate: sampleRate, Freqs: freqs, Window: int(sampleRate / 50),
		MinFraction: 0.6, MinLevel: math.Pow(10, -30.0/20), MinWindows: 8, next: -1, class: -1}
}

// BeepFreqs are the simulator's beep frequencies by class.
func BeepFreqs() []float64 {
	f := make([]float64, 8)
	for k := range f {
		f[k] = 700 + 150*float64(k)
	}
	return f
}

// Reset forgets partial windows and any run in progress (after a media gap).
func (d *Detector) Reset() {
	d.buf, d.next, d.class, d.runLen, d.misses, d.reported, d.peak = d.buf[:0], -1, -1, 0, 0, false, 0
	d.primed, d.quiet, d.truncated = false, 0, false
}

// Push adds PCM starting at media time start and returns onsets confirmed by it. A jump in media
// time of more than one sample resets the detector.
func (d *Detector) Push(start time.Duration, pcm []int16) []Onset {
	sample := time.Duration(float64(time.Second) / d.SampleRate)
	if d.next >= 0 && (start-d.next > sample || d.next-start > sample) {
		d.Reset()
	}
	if len(d.buf) == 0 {
		d.bufStart = start
	}
	for _, s := range pcm {
		d.buf = append(d.buf, float64(s)/32768)
	}
	d.next = start + time.Duration(len(pcm))*sample
	var out []Onset
	for len(d.buf) >= d.Window {
		if o, ok := d.window(d.buf[:d.Window], d.bufStart); ok {
			out = append(out, o)
		}
		d.buf = d.buf[:copy(d.buf, d.buf[d.Window:])]
		d.bufStart += time.Duration(d.Window) * sample
	}
	return out
}

func (d *Detector) window(x []float64, at time.Duration) (Onset, bool) {
	best, bestAmp := -1, 0.0
	for k, f := range d.Freqs {
		amp, frac := Tone(x, d.SampleRate, f)
		if frac >= d.MinFraction && amp >= d.MinLevel && amp > bestAmp {
			best, bestAmp = k, amp
		}
	}
	if best >= 0 {
		d.quiet = 0
	}
	switch {
	case best >= 0 && best == d.class:
		d.runLen++
		d.misses = 0
		d.peak = math.Max(d.peak, bestAmp)
	case best >= 0:
		d.class, d.runStart, d.runLen, d.misses, d.peak, d.reported = best, at, 1, 0, bestAmp, false
		d.truncated = !d.primed
	default:
		if d.quiet++; d.quiet >= quietToPrime {
			d.primed = true
		}
		// One stray window does not end a run; two do.
		if d.misses++; d.misses >= 2 {
			d.class, d.runLen, d.reported, d.truncated = -1, 0, false, false
		}
		return Onset{}, false
	}
	if d.runLen >= d.MinWindows && !d.reported && !d.truncated {
		d.reported = true
		return Onset{Class: d.class, FreqHz: d.Freqs[d.class], Media: d.runStart, LevelDBFS: 20 * math.Log10(d.peak)}, true
	}
	return Onset{}, false
}

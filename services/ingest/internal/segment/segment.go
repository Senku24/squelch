// Package segment splits carrier audio into transmissions (carrier events + energy VAD).
//
// Rules, applied in order:
//  1. A transmission is a contiguous run: each frame starts 20 ms after the previous one and has
//     the next seq. Any discontinuity starts a new run.
//  2. Inside a run, a quiet stretch of at least MinGap between voiced audio splits it at the
//     middle of the gap (one carrier holding several calls, e.g. a slow stuck mic). Voiced means
//     more than VoiceAboveDB over the run's noise reference (20th percentile frame level).
//  3. No transmission exceeds MaxFrames (hard split; the schema caps transmissions at 120 s).
//
// Every input frame lands in exactly one output transmission: nothing is dropped.
package segment

import (
	"math"
	"sort"

	"github.com/squelch/squelch/packages/edgekit/backfill"
)

const (
	FrameMs      = backfill.FrameMs
	MinGapFrames = 1500 / FrameMs  // 1.5 s
	MaxFrames    = 60000 / FrameMs // 60 s
	VoiceAboveDB = 6.0
	silenceDB    = -100.0
)

// Decoder decodes one 20 ms Opus packet to PCM.
type Decoder interface {
	Decode(packet []byte) ([]int16, error)
}

// Split segments frames (any order of arrival is not supported: frames must be in seq order).
// newDecoder is called once per run; nil disables VAD (rules 1 and 3 only).
func Split(frames []backfill.Frame, newDecoder func() (Decoder, error)) [][]backfill.Frame {
	var out [][]backfill.Frame
	for _, run := range runs(frames) {
		var pieces [][]backfill.Frame
		if newDecoder != nil && len(run) > 2*MinGapFrames {
			if dec, err := newDecoder(); err == nil {
				pieces = splitQuiet(run, levels(run, dec))
				if c, ok := dec.(interface{ Close() }); ok {
					c.Close()
				}
			}
		}
		if pieces == nil {
			pieces = [][]backfill.Frame{run}
		}
		for _, p := range pieces {
			for len(p) > MaxFrames {
				out = append(out, p[:MaxFrames])
				p = p[MaxFrames:]
			}
			out = append(out, p)
		}
	}
	return out
}

func runs(frames []backfill.Frame) [][]backfill.Frame {
	var out [][]backfill.Frame
	start := 0
	for i := 1; i <= len(frames); i++ {
		if i == len(frames) || frames[i].Seq != frames[i-1].Seq+1 || frames[i].StartMs != frames[i-1].StartMs+FrameMs {
			if i > start {
				out = append(out, frames[start:i])
			}
			start = i
		}
	}
	return out
}

// levels returns each frame's RMS level in dBFS.
func levels(run []backfill.Frame, dec Decoder) []float64 {
	db := make([]float64, len(run))
	for i, f := range run {
		pcm, err := dec.Decode(f.Opus)
		if err != nil || len(pcm) == 0 {
			db[i] = silenceDB
			continue
		}
		var sum float64
		for _, s := range pcm {
			v := float64(s) / math.MaxInt16
			sum += v * v
		}
		db[i] = max(silenceDB, 10*math.Log10(sum/float64(len(pcm))+1e-12))
	}
	return db
}

func splitQuiet(run []backfill.Frame, db []float64) [][]backfill.Frame {
	sorted := append([]float64(nil), db...)
	sort.Float64s(sorted)
	ref := sorted[len(sorted)/5]
	voiced := func(i int) bool { return db[i] > ref+VoiceAboveDB }

	var cuts []int
	lastVoiced := -1
	for i := range run {
		if !voiced(i) {
			continue
		}
		if lastVoiced >= 0 && i-lastVoiced-1 >= MinGapFrames {
			cuts = append(cuts, lastVoiced+1+(i-lastVoiced-1)/2)
		}
		lastVoiced = i
	}
	if len(cuts) == 0 {
		return nil
	}
	var out [][]backfill.Frame
	prev := 0
	for _, c := range cuts {
		out = append(out, run[prev:c])
		prev = c
	}
	return append(out, run[prev:])
}

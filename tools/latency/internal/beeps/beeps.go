// Package beeps reads the simulator's beep log (tools/simulator --beep-log) and matches beeps
// detected at the player back to the beeps that went on air.
//
// A beep's frequency codes its index (700 + 150·(i mod 8) Hz), so a detected tone of class k
// can only be one of the logged beeps with that frequency. Among those, the match is the latest
// one that aired at or before the ear time and no more than MaxLatency before it. That is
// unambiguous while MaxLatency is shorter than 8 beep intervals (the class repeat period).
package beeps

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"time"
)

// Record is one beep-log line (tools/simulator/internal/edgesim.BeepRecord).
type Record struct {
	I          int     `json:"i"`
	FeedID     string  `json:"feed_id"`
	FreqHz     float64 `json:"freq_hz"`
	AirMs      int64   `json:"air_ms"`       // edge start_ts_ms of the beep's first frame
	SentWallMs int64   `json:"sent_wall_ms"` // when the simulator wrote that frame
}

// Air is the record's air time.
func (r Record) Air() time.Time { return time.UnixMilli(r.AirMs) }

// Read parses a JSONL beep log. Lines for other feeds are dropped when feedID is set. A torn
// last line (the simulator may be appending) is ignored.
func Read(r io.Reader, feedID string) ([]Record, error) {
	var out []Record
	sc := bufio.NewScanner(r)
	var torn error
	for line := 1; sc.Scan(); line++ {
		b := sc.Bytes()
		if len(b) == 0 {
			continue
		}
		if torn != nil {
			return nil, torn // a bad line followed by more lines is corruption, not a torn tail
		}
		var rec Record
		if err := json.Unmarshal(b, &rec); err != nil {
			torn = fmt.Errorf("beep log line %d: %w", line, err)
			continue
		}
		if rec.AirMs <= 0 || rec.FreqHz <= 0 {
			return nil, fmt.Errorf("beep log line %d: missing air_ms or freq_hz", line)
		}
		if feedID == "" || rec.FeedID == feedID {
			out = append(out, rec)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].AirMs < out[j].AirMs })
	return out, nil
}

// ReadFile reads a beep log file.
func ReadFile(path, feedID string) ([]Record, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Read(f, feedID)
}

// Heard is a beep detected at the player.
type Heard struct {
	FreqHz float64
	Media  time.Duration // media time of the onset (unix time on the feed timeline)
	Ear    time.Time     // when the player output the onset
}

// Match is a heard beep matched to its log record.
type Match struct {
	Record
	MediaMs    int64   `json:"media_ms"`
	EarMs      int64   `json:"ear_ms"`
	AirToEarS  float64 `json:"air_to_ear_seconds"`
	MediaLagMs int64   `json:"media_lag_ms"` // media time − air time: the relay's timeline offset
}

// Result of matching.
type Result struct {
	Matched   []Match  `json:"matched"`
	Missed    []Record `json:"missed"`    // expected but never heard
	Unmatched []Heard  `json:"unmatched"` // heard but matching no expected record
}

// Options bound matching.
type Options struct {
	MaxLatency time.Duration // longest air-to-ear accepted for a match
	// Beeps aired in [From, To] are expected to be heard; a missing one is Missed. Beeps
	// outside the window may still match but are never Missed.
	From, To time.Time
	// FreqTolerance is how close a heard frequency must be to a record's (default 1 Hz).
	FreqTolerance float64
}

// Do matches heard beeps to records.
func Do(heard []Heard, recs []Record, o Options) Result {
	if o.FreqTolerance <= 0 {
		o.FreqTolerance = 1
	}
	hs := append([]Heard(nil), heard...)
	sort.SliceStable(hs, func(i, j int) bool { return hs[i].Ear.Before(hs[j].Ear) })
	used := make([]bool, len(recs))
	var res Result
	for _, h := range hs {
		best := -1
		for i, r := range recs {
			if used[i] || math.Abs(r.FreqHz-h.FreqHz) > o.FreqTolerance {
				continue
			}
			lat := h.Ear.Sub(r.Air())
			if lat < 0 || lat > o.MaxLatency {
				continue
			}
			if best < 0 || r.AirMs > recs[best].AirMs {
				best = i
			}
		}
		if best < 0 {
			res.Unmatched = append(res.Unmatched, h)
			continue
		}
		used[best] = true
		r := recs[best]
		mediaMs := h.Media.Milliseconds()
		res.Matched = append(res.Matched, Match{Record: r, MediaMs: mediaMs, EarMs: h.Ear.UnixMilli(),
			AirToEarS: h.Ear.Sub(r.Air()).Seconds(), MediaLagMs: mediaMs - r.AirMs})
	}
	for i, r := range recs {
		a := r.Air()
		if !used[i] && !a.Before(o.From) && !a.After(o.To) {
			res.Missed = append(res.Missed, r)
		}
	}
	sort.SliceStable(res.Matched, func(i, j int) bool { return res.Matched[i].AirMs < res.Matched[j].AirMs })
	return res
}

// Latencies returns the matched air-to-ear latencies in seconds plus +Inf for every missed beep:
// a beep that never reached the ear counts against the percentiles.
func (r Result) Latencies() []float64 {
	out := make([]float64, 0, len(r.Matched)+len(r.Missed))
	for _, m := range r.Matched {
		out = append(out, m.AirToEarS)
	}
	for range r.Missed {
		out = append(out, math.Inf(1))
	}
	return out
}

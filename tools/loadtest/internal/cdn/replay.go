package cdn

import (
	"bufio"
	"container/heap"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LogEntry is one request from a CDN access log.
type LogEntry struct {
	Offset time.Duration
	Ref    Ref
}

// ParseLog reads an access log. Each line is either
//
//	<offset_ms|RFC3339 timestamp> <path>        (space or tab separated, extra fields ignored)
//	{"t_ms": 1234, "path": "/v1/live/..."}       or {"ts": "2026-12-11T10:00:00.123Z", "path": ...}
//
// Timestamps become offsets from the earliest line. Lines whose path is not a relay media URL
// are skipped and counted.
func ParseLog(r io.Reader) (entries []LogEntry, skipped int, err error) {
	type raw struct {
		at   time.Time
		ms   int64
		abs  bool
		path string
	}
	var rows []raw
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' {
			continue
		}
		var rw raw
		if line[0] == '{' {
			var j struct {
				TMS  *int64 `json:"t_ms"`
				TS   string `json:"ts"`
				Path string `json:"path"`
			}
			if json.Unmarshal([]byte(line), &j) != nil {
				skipped++
				continue
			}
			rw.path = j.Path
			switch {
			case j.TMS != nil:
				rw.ms = *j.TMS
			case j.TS != "":
				t, err := time.Parse(time.RFC3339Nano, j.TS)
				if err != nil {
					skipped++
					continue
				}
				rw.at, rw.abs = t, true
			default:
				skipped++
				continue
			}
		} else {
			f := strings.Fields(line)
			if len(f) < 2 {
				skipped++
				continue
			}
			rw.path = f[1]
			if ms, err := strconv.ParseInt(f[0], 10, 64); err == nil {
				rw.ms = ms
			} else if t, err := time.Parse(time.RFC3339Nano, f[0]); err == nil {
				rw.at, rw.abs = t, true
			} else {
				skipped++
				continue
			}
		}
		rows = append(rows, rw)
	}
	if err := sc.Err(); err != nil {
		return nil, skipped, err
	}
	var first time.Time
	for _, rw := range rows {
		if rw.abs && (first.IsZero() || rw.at.Before(first)) {
			first = rw.at
		}
	}
	for _, rw := range rows {
		ref, ok := ParsePath(rw.path)
		if !ok {
			skipped++
			continue
		}
		off := time.Duration(rw.ms) * time.Millisecond
		if rw.abs {
			off = rw.at.Sub(first)
		}
		entries = append(entries, LogEntry{Offset: off, Ref: ref})
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Offset < entries[j].Offset })
	if len(entries) > 0 && entries[0].Offset != 0 {
		base := entries[0].Offset
		for i := range entries {
			entries[i].Offset -= base
		}
	}
	return entries, skipped, nil
}

// Rewriter maps logged requests onto today's live stream: the target stream root, and media
// sequence numbers shifted so the log's first msn lines up with the current live edge (scaled
// by the replay speed, since the live stream advances in real time).
type Rewriter struct {
	Bases     map[string]string // rendition → stream root; a missing rendition uses Fallback
	Fallback  string
	Speed     float64
	firstLog  map[string]int // rendition → first msn in the log
	liveStart map[string]int // rendition → live msn at replay start
}

// d60 lags rt by 60 s of segments plus the one in progress.
const d60LagSegments = 31

// NewRewriter computes msn anchors from the log and the current rt live segment.
func NewRewriter(entries []LogEntry, bases map[string]string, fallback string, speed float64, liveRTSegment int) *Rewriter {
	if speed <= 0 {
		speed = 1
	}
	rw := &Rewriter{Bases: bases, Fallback: fallback, Speed: speed, firstLog: map[string]int{}, liveStart: map[string]int{}}
	for _, e := range entries {
		m := e.Ref.MSN
		if e.Ref.Kind == KindPlaylistBlock {
			m = e.Ref.BlockMSN
		}
		if m < 0 {
			continue
		}
		if cur, ok := rw.firstLog[e.Ref.Rendition]; !ok || m < cur {
			rw.firstLog[e.Ref.Rendition] = m
		}
	}
	rw.liveStart["rt"] = liveRTSegment
	rw.liveStart["d60"] = liveRTSegment - d60LagSegments
	return rw
}

func (rw *Rewriter) shift(rendition string, m int) int {
	first, ok := rw.firstLog[rendition]
	if !ok {
		return m
	}
	return rw.liveStart[rendition] + int(math.Round(float64(m-first)/rw.Speed))
}

// URL rewrites one logged request.
func (rw *Rewriter) URL(r Ref) (string, Kind) {
	base, ok := rw.Bases[r.Rendition]
	if !ok {
		base = rw.Fallback
	}
	out := r
	if out.MSN >= 0 {
		out.MSN = rw.shift(r.Rendition, r.MSN)
	}
	if out.BlockMSN >= 0 {
		out.BlockMSN = rw.shift(r.Rendition, r.BlockMSN)
	}
	return out.Path(base), out.Kind
}

// ReplaySource emits each log entry mult times at offset/speed, spreading the copies
// uniformly over jitter so they do not land in the same microsecond. It is lazy: memory is
// bounded by the entries inside one jitter window.
type ReplaySource struct {
	entries []LogEntry
	mult    int
	speed   float64
	jitter  time.Duration
	rng     *rand.Rand
	next    int
	h       arrHeap
	mu      sync.RWMutex
	emitted []int // entry index per emitted arrival (k)
}

// NewReplaySource builds the source. mult >= 1, speed > 0.
func NewReplaySource(entries []LogEntry, mult int, speed float64, jitter time.Duration, seed uint64) *ReplaySource {
	if mult < 1 {
		mult = 1
	}
	if speed <= 0 {
		speed = 1
	}
	return &ReplaySource{entries: entries, mult: mult, speed: speed, jitter: jitter, rng: rand.New(rand.NewPCG(seed, ^seed))}
}

type arr struct {
	at  time.Duration
	idx int
}
type arrHeap []arr

func (h arrHeap) Len() int           { return len(h) }
func (h arrHeap) Less(i, j int) bool { return h[i].at < h[j].at }
func (h arrHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *arrHeap) Push(x any)        { *h = append(*h, x.(arr)) }
func (h *arrHeap) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}

func (s *ReplaySource) base(i int) time.Duration {
	return time.Duration(float64(s.entries[i].Offset) / s.speed)
}

// Next implements profile.Source.
func (s *ReplaySource) Next() (time.Duration, bool) {
	// Expand every entry whose base offset could precede the current heap minimum.
	for s.next < len(s.entries) && (s.h.Len() == 0 || s.base(s.next) <= s.h[0].at) {
		b := s.base(s.next)
		for c := 0; c < s.mult; c++ {
			off := b
			if s.jitter > 0 && s.mult > 1 {
				off += time.Duration(s.rng.Int64N(int64(s.jitter)))
			}
			heap.Push(&s.h, arr{at: off, idx: s.next})
		}
		s.next++
	}
	if s.h.Len() == 0 {
		return 0, false
	}
	a := heap.Pop(&s.h).(arr)
	s.mu.Lock()
	s.emitted = append(s.emitted, a.idx)
	s.mu.Unlock()
	return a.at, true
}

// Entry returns the log entry behind arrival k (safe to call from concurrent callbacks).
func (s *ReplaySource) Entry(k int) (LogEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if k < 0 || k >= len(s.emitted) {
		return LogEntry{}, fmt.Errorf("arrival %d out of range", k)
	}
	return s.entries[s.emitted[k]], nil
}

// Total is the number of arrivals the replay will produce.
func (s *ReplaySource) Total() int { return len(s.entries) * s.mult }

// Span is the replay's duration after speed-up.
func (s *ReplaySource) Span() time.Duration {
	if len(s.entries) == 0 {
		return 0
	}
	return s.base(len(s.entries)-1) + s.jitter
}

// Package backfill implements the backfill upload format of the edge protocol
// (contracts/edge-protocol.md, "Backfill file") and the range arithmetic both ends use.
//
// A backfill file is a chained Ogg Opus file with one logical stream per run of consecutive
// frames. Each stream's OpusTags carries SQUELCH_FEED_ID, SQUELCH_START_MS and SQUELCH_FIRST_SEQ,
// so every packet's start time and seq are exact without padding silence between transmissions.
package backfill

import (
	"bytes"
	"errors"
	"fmt"
	"hash/fnv"
	"sort"
	"strconv"

	"github.com/squelch/squelch/packages/edgekit/oggopus"
)

// FrameMs is the duration of one Opus frame.
const FrameMs = 20

// Tag names in each stream's OpusTags.
const (
	TagFeedID   = "SQUELCH_FEED_ID"
	TagStartMs  = "SQUELCH_START_MS"
	TagFirstSeq = "SQUELCH_FIRST_SEQ"
)

// Frame is one 20 ms Opus frame with its edge seq and start time.
type Frame struct {
	Seq     uint32
	StartMs int64
	Opus    []byte
}

// Run is a sequence of consecutive frames: each starts FrameMs after the previous one and has
// the next seq (uint32 wraps).
type Run struct {
	StartMs  int64
	FirstSeq uint32
	Packets  [][]byte
}

// EndMs is the end of the run's last frame.
func (r Run) EndMs() int64 { return r.StartMs + int64(len(r.Packets))*FrameMs }

// Frames expands the run.
func (r Run) Frames() []Frame {
	out := make([]Frame, len(r.Packets))
	for i, p := range r.Packets {
		out[i] = Frame{Seq: r.FirstSeq + uint32(i), StartMs: r.StartMs + int64(i)*FrameMs, Opus: p}
	}
	return out
}

// Runs splits frames (sorted by StartMs) into runs of consecutive frames.
func Runs(frames []Frame) []Run {
	var out []Run
	for i, f := range frames {
		if i > 0 {
			prev := frames[i-1]
			if f.StartMs == prev.StartMs+FrameMs && f.Seq == prev.Seq+1 {
				r := &out[len(out)-1]
				r.Packets = append(r.Packets, f.Opus)
				continue
			}
		}
		out = append(out, Run{StartMs: f.StartMs, FirstSeq: f.Seq, Packets: [][]byte{f.Opus}})
	}
	return out
}

// Build writes frames (sorted by StartMs, at least one) of one feed as a backfill file.
func Build(feedID string, frames []Frame) ([]byte, error) {
	if len(frames) == 0 {
		return nil, errors.New("backfill: no frames")
	}
	var buf bytes.Buffer
	for _, r := range Runs(frames) {
		h := fnv.New32a()
		fmt.Fprintf(h, "%s/%d/%d", feedID, r.StartMs, r.FirstSeq)
		tags := []string{
			TagFeedID + "=" + feedID,
			TagStartMs + "=" + strconv.FormatInt(r.StartMs, 10),
			TagFirstSeq + "=" + strconv.FormatUint(uint64(r.FirstSeq), 10),
		}
		w, err := oggopus.NewWriterTags(&buf, h.Sum32(), oggopus.Head{Channels: 1, PreSkip: oggopus.DefaultPreSkip, InputSampleRate: 16000}, 0, tags)
		if err != nil {
			return nil, err
		}
		for _, p := range r.Packets {
			if err := w.WritePacket(p); err != nil {
				return nil, err
			}
		}
		if err := w.Close(); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

// Parse reads a backfill file. Every stream must carry the three tags and name the same feed.
func Parse(data []byte) (feedID string, runs []Run, err error) {
	f, err := oggopus.Read(bytes.NewReader(data))
	if err != nil {
		return "", nil, err
	}
	for i, l := range f.Links {
		id, ok1 := l.Tag(TagFeedID)
		start, ok2 := l.Tag(TagStartMs)
		seq, ok3 := l.Tag(TagFirstSeq)
		if !ok1 || !ok2 || !ok3 {
			return "", nil, fmt.Errorf("backfill: stream %d lacks %s/%s/%s", i, TagFeedID, TagStartMs, TagFirstSeq)
		}
		if i == 0 {
			feedID = id
		} else if id != feedID {
			return "", nil, fmt.Errorf("backfill: stream %d is feed %s, file is %s", i, id, feedID)
		}
		startMs, err := strconv.ParseInt(start, 10, 64)
		if err != nil {
			return "", nil, fmt.Errorf("backfill: stream %d: %s: %w", i, TagStartMs, err)
		}
		firstSeq, err := strconv.ParseUint(seq, 10, 32)
		if err != nil {
			return "", nil, fmt.Errorf("backfill: stream %d: %s: %w", i, TagFirstSeq, err)
		}
		if len(l.Packets) == 0 {
			return "", nil, fmt.Errorf("backfill: stream %d has no packets", i)
		}
		runs = append(runs, Run{StartMs: startMs, FirstSeq: uint32(firstSeq), Packets: l.Packets})
	}
	return feedID, runs, nil
}

// Range is a half-open time interval [From, To) in epoch ms. A frame is in the range when its
// start time is.
type Range struct {
	From int64 `json:"from_ms"`
	To   int64 `json:"to_ms"`
}

// Empty reports whether the range holds no time.
func (r Range) Empty() bool { return r.To <= r.From }

// Contains reports whether t is in the range.
func (r Range) Contains(t int64) bool { return t >= r.From && t < r.To }

// Set is a normalised set of ranges: sorted, non-overlapping, non-adjacent.
type Set struct{ rs []Range }

// Ranges returns a copy of the set's ranges.
func (s *Set) Ranges() []Range { return append([]Range(nil), s.rs...) }

// Len is the number of disjoint ranges.
func (s *Set) Len() int { return len(s.rs) }

// Add merges r into the set.
func (s *Set) Add(r Range) {
	if r.Empty() {
		return
	}
	out := s.rs[:0:0]
	for _, x := range s.rs {
		if x.To < r.From || x.From > r.To { // disjoint and not adjacent
			out = append(out, x)
			continue
		}
		r.From, r.To = min(r.From, x.From), max(r.To, x.To)
	}
	out = append(out, r)
	sort.Slice(out, func(i, j int) bool { return out[i].From < out[j].From })
	s.rs = out
}

// Remove subtracts r from the set.
func (s *Set) Remove(r Range) {
	if r.Empty() {
		return
	}
	var out []Range
	for _, x := range s.rs {
		if x.To <= r.From || x.From >= r.To {
			out = append(out, x)
			continue
		}
		if x.From < r.From {
			out = append(out, Range{x.From, r.From})
		}
		if x.To > r.To {
			out = append(out, Range{r.To, x.To})
		}
	}
	s.rs = out
}

// Covers reports whether t is inside the set.
func (s *Set) Covers(t int64) bool {
	i := sort.Search(len(s.rs), func(i int) bool { return s.rs[i].To > t })
	return i < len(s.rs) && s.rs[i].From <= t
}

// Missing returns the parts of r not covered by the set.
func (s *Set) Missing(r Range) []Range {
	var out []Range
	cur := r.From
	for _, x := range s.rs {
		if x.To <= cur {
			continue
		}
		if x.From >= r.To {
			break
		}
		if x.From > cur {
			out = append(out, Range{cur, x.From})
		}
		cur = max(cur, x.To)
		if cur >= r.To {
			break
		}
	}
	if cur < r.To {
		out = append(out, Range{cur, r.To})
	}
	return out
}

// TrimBefore drops everything before t.
func (s *Set) TrimBefore(t int64) { s.Remove(Range{From: -1 << 62, To: t}) }

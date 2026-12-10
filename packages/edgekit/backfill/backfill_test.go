package backfill

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/squelch/squelch/packages/edgekit/oggopus"
)

func frames(startMs int64, firstSeq uint32, n int) []Frame {
	out := make([]Frame, n)
	for i := range out {
		out[i] = Frame{Seq: firstSeq + uint32(i), StartMs: startMs + int64(i)*FrameMs, Opus: []byte{0xf8, byte(i), byte(firstSeq)}}
	}
	return out
}

func TestBuildParseRoundTrip(t *testing.T) {
	// Two transmissions with silence between, then a seq gap at a contiguous time (a dropped frame
	// re-numbered after a restart) which must also split the run.
	in := append(frames(1_000_000, 10, 50), frames(1_005_000, 60, 30)...)
	in = append(in, frames(1_005_600, 200, 5)...)
	data, err := Build("feed-a", in)
	if err != nil {
		t.Fatal(err)
	}
	feed, runs, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if feed != "feed-a" || len(runs) != 3 {
		t.Fatalf("feed %q, %d runs", feed, len(runs))
	}
	var out []Frame
	for _, r := range runs {
		out = append(out, r.Frames()...)
	}
	if !reflect.DeepEqual(in, out) {
		t.Fatal("frames changed in the round trip")
	}
	if runs[0].EndMs() != 1_001_000 || runs[1].FirstSeq != 60 {
		t.Fatalf("runs: %+v", runs[:2])
	}
	// A backfill file is still a valid Ogg Opus file for generic readers.
	f, err := oggopus.Read(bytes.NewReader(data))
	if err != nil || len(f.Packets) != len(in) || len(f.Links) != 3 {
		t.Fatalf("generic read: %v, %d packets", err, len(f.Packets))
	}
}

func TestParseRejectsUntaggedOrMixedFiles(t *testing.T) {
	plain, _ := oggopus.Encode([][]byte{{1}, {2}}, 1, oggopus.Head{Channels: 1})
	if _, _, err := Parse(plain); err == nil {
		t.Fatal("untagged file accepted")
	}
	a, _ := Build("feed-a", frames(0, 0, 3))
	b, _ := Build("feed-b", frames(1000, 3, 3))
	if _, _, err := Parse(append(a, b...)); err == nil {
		t.Fatal("file mixing feeds accepted")
	}
	if _, err := Build("feed-a", nil); err == nil {
		t.Fatal("empty build accepted")
	}
}

func TestSet(t *testing.T) {
	var s Set
	s.Add(Range{0, 20})
	s.Add(Range{20, 40}) // adjacent: merges
	s.Add(Range{100, 200})
	s.Add(Range{150, 260})
	if got := s.Ranges(); !reflect.DeepEqual(got, []Range{{0, 40}, {100, 260}}) {
		t.Fatalf("add: %v", got)
	}
	if got := s.Missing(Range{-10, 300}); !reflect.DeepEqual(got, []Range{{-10, 0}, {40, 100}, {260, 300}}) {
		t.Fatalf("missing: %v", got)
	}
	if got := s.Missing(Range{110, 120}); got != nil {
		t.Fatalf("missing inside coverage: %v", got)
	}
	s.Remove(Range{10, 120})
	if got := s.Ranges(); !reflect.DeepEqual(got, []Range{{0, 10}, {120, 260}}) {
		t.Fatalf("remove: %v", got)
	}
	if !s.Covers(0) || s.Covers(10) || !s.Covers(259) || s.Covers(260) {
		t.Fatal("covers")
	}
	s.TrimBefore(200)
	if got := s.Ranges(); !reflect.DeepEqual(got, []Range{{200, 260}}) {
		t.Fatalf("trim: %v", got)
	}
}

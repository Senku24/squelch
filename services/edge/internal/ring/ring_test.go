package ring

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const feed = "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b"

func payload(seq uint32) []byte { return bytes.Repeat([]byte{byte(seq), byte(seq >> 8)}, 30) }

func fill(t *testing.T, r *Ring, startMs int64, firstSeq uint32, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		seq := firstSeq + uint32(i)
		if err := r.Append(feed, Frame{Seq: seq, StartMs: startMs + int64(i)*20, Opus: payload(seq)}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAppendRangeAcrossSegments(t *testing.T) {
	r, err := Open(Options{Dir: t.TempDir(), SegmentMs: 1000})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	fill(t, r, 10_000, 0, 200)  // 10.0-14.0 s, 4 segments
	fill(t, r, 20_000, 200, 50) // after a silence
	got, err := r.Range(feed, 13_500, 20_100)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 25+5 || got[0].StartMs != 13_500 || got[0].Seq != 175 || got[29].StartMs != 20_080 {
		t.Fatalf("range: %d frames, first %+v", len(got), got[0])
	}
	if !bytes.Equal(got[3].Opus, payload(got[3].Seq)) {
		t.Fatal("payload mismatch")
	}
	if seq, ms, ok := r.Last(feed); !ok || seq != 249 || ms != 20_980 {
		t.Fatalf("last %d %d", seq, ms)
	}
	if err := r.Append(feed, Frame{Seq: 250, StartMs: 20_980, Opus: []byte{1}}); err == nil {
		t.Fatal("non-increasing start accepted")
	}
	if got, _ := r.Range("unknown", 0, 1<<40); got != nil {
		t.Fatal("unknown feed returned frames")
	}
}

func TestReopenRecoversTornTail(t *testing.T) {
	dir := t.TempDir()
	r, err := Open(Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	fill(t, r, 0, 0, 100)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	// Simulate power loss in the middle of a record.
	segs, _ := filepath.Glob(filepath.Join(dir, feed, "*.seg"))
	f, _ := os.OpenFile(segs[len(segs)-1], os.O_WRONLY|os.O_APPEND, 0)
	f.Write([]byte{1, 2, 3, 4, 5, 6, 7})
	f.Close()

	r, err = Open(Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if seq, ms, ok := r.Last(feed); !ok || seq != 99 || ms != 1980 {
		t.Fatalf("last after recovery: %d %d %v", seq, ms, ok)
	}
	fill(t, r, 2000, 100, 10) // appends continue in a new segment
	all, err := r.Range(feed, 0, 1<<40)
	if err != nil || len(all) != 110 {
		t.Fatalf("after reopen: %d frames, %v", len(all), err)
	}
}

func TestPruneByRetentionAndSize(t *testing.T) {
	r, err := Open(Options{Dir: t.TempDir(), SegmentMs: 1000, Retention: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	base := int64(1_700_000_000_000)
	fill(t, r, base, 0, 500) // 10 s of frames
	n, err := r.Prune(base + time.Hour.Milliseconds() + 5_000)
	if err != nil || n != 5 {
		t.Fatalf("retention pruned %d segments (%v), want 5", n, err)
	}
	if first, _ := r.Oldest(feed); first != base+5_000 {
		t.Fatalf("oldest %d", first-base)
	}
	r.opt.MaxBytes = r.Bytes("") / 2
	if _, err := r.Prune(base); err != nil {
		t.Fatal(err)
	}
	if r.Bytes("") > r.opt.MaxBytes {
		t.Fatalf("size %d over cap %d", r.Bytes(""), r.opt.MaxBytes)
	}
	if _, _, ok := r.Last(feed); !ok {
		t.Fatal("the segment being written was deleted")
	}
}

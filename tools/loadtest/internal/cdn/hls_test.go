package cdn

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

const feed = "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b"

func TestParsePathKinds(t *testing.T) {
	base := "/v1/live/" + feed + "/rt/123.abc/"
	cases := []struct {
		path string
		kind Kind
		msn  int
		part int
	}{
		{base + "master.m3u8", KindMaster, -1, -1},
		{base + "opus.m3u8", KindPlaylist, -1, -1},
		{base + "aac.m3u8?_HLS_msn=10&_HLS_part=2", KindPlaylistBlock, -1, -1},
		{base + "opus/init.mp4", KindInit, -1, -1},
		{base + "opus/881234.m4s", KindSegment, 881234, -1},
		{base + "aac/881234.3.m4s", KindPart, 881234, 3},
	}
	for _, c := range cases {
		r, ok := ParsePath(c.path)
		if !ok {
			t.Fatalf("ParsePath(%q) failed", c.path)
		}
		if r.Kind != c.kind || r.MSN != c.msn || r.Part != c.part || r.Feed != feed || r.Token != "123.abc" {
			t.Fatalf("ParsePath(%q) = %+v", c.path, r)
		}
		// Round trip.
		if got := r.Path(base); got != c.path {
			t.Fatalf("round trip %q -> %q", c.path, got)
		}
	}
	r, _ := ParsePath(base + "aac.m3u8?_HLS_msn=10&_HLS_part=2")
	if r.BlockMSN != 10 || r.BlockPart != 2 || r.Codec != "aac" {
		t.Fatalf("blocking ref %+v", r)
	}
	for _, bad := range []string{"/v1/feeds/x", base + "vorbis/1.m4s", "/v1/live/" + feed + "/hd/t/opus.m3u8", base + "opus/x.m4s", base + "a/b/c"} {
		if _, ok := ParsePath(bad); ok {
			t.Errorf("ParsePath(%q) should fail", bad)
		}
	}
}

func TestStreamBase(t *testing.T) {
	b, codec, err := StreamBase("https://cdn.example/v1/live/" + feed + "/d60/9.sig/aac.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	if b != "https://cdn.example/v1/live/"+feed+"/d60/9.sig/" || codec != "aac" {
		t.Fatalf("got %q %q", b, codec)
	}
	if _, _, err := StreamBase("https://cdn.example/other"); err == nil {
		t.Fatal("expected error")
	}
}

func TestParsePlaylist(t *testing.T) {
	pl := `#EXTM3U
#EXT-X-VERSION:9
#EXT-X-TARGETDURATION:2
#EXT-X-MEDIA-SEQUENCE:100
#EXT-X-MAP:URI="opus/init.mp4"
#EXTINF:2.000,
opus/100.m4s
#EXT-X-PART:DURATION=0.4,URI="opus/101.0.m4s",INDEPENDENT=YES
#EXTINF:2.000,
opus/101.m4s
#EXT-X-PART:DURATION=0.4,URI="opus/102.0.m4s",INDEPENDENT=YES
#EXT-X-PRELOAD-HINT:TYPE=PART,URI="opus/102.1.m4s"
`
	e, err := ParsePlaylist(strings.NewReader(pl))
	if err != nil {
		t.Fatal(err)
	}
	if e.LastSegment != 101 || e.HintMSN != 102 || e.HintPart != 1 {
		t.Fatalf("edge %+v", e)
	}
	if m, p, ok := e.LastPublishedPart(); !ok || m != 102 || p != 0 {
		t.Fatalf("last part %d.%d", m, p)
	}
	e.HintPart = 0
	if m, p, _ := e.LastPublishedPart(); m != 101 || p != 4 {
		t.Fatalf("wrap: %d.%d", m, p)
	}
}

func TestParseLogAndRewrite(t *testing.T) {
	log := `# comment
2026-12-11T10:00:00.000Z /v1/live/` + feed + `/rt/old.tok/opus/500.m4s
2026-12-11T10:00:00.400Z /v1/live/` + feed + `/rt/old.tok/opus/500.1.m4s 200 1234
{"ts":"2026-12-11T10:00:02.000Z","path":"/v1/live/` + feed + `/rt/old.tok/opus.m3u8?_HLS_msn=501&_HLS_part=0"}
2026-12-11T10:00:01.000Z /v1/live/` + feed + `/d60/old.tok/opus/470.m4s
2026-12-11T10:00:01.000Z /favicon.ico
garbage
`
	entries, skipped, err := ParseLog(strings.NewReader(log))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 || skipped != 2 {
		t.Fatalf("entries %d skipped %d", len(entries), skipped)
	}
	if entries[0].Offset != 0 || entries[3].Offset != 2*time.Second {
		t.Fatalf("offsets %v %v", entries[0].Offset, entries[3].Offset)
	}
	rw := NewRewriter(entries, map[string]string{"rt": "https://cdn/v1/live/f/rt/new.tok/"}, "https://cdn/v1/live/f/d60/new.tok/", 1, 9000)
	u, k := rw.URL(entries[0].Ref)
	if u != "https://cdn/v1/live/f/rt/new.tok/opus/9000.m4s" || k != KindSegment {
		t.Fatalf("rewrite seg: %s %s", u, k)
	}
	u, k = rw.URL(entries[3].Ref)
	if u != "https://cdn/v1/live/f/rt/new.tok/opus.m3u8?_HLS_msn=9001&_HLS_part=0" || k != KindPlaylistBlock {
		t.Fatalf("rewrite block: %s %s", u, k)
	}
	u, _ = rw.URL(entries[2].Ref) // d60 entry at 1 s
	if u != "https://cdn/v1/live/f/d60/new.tok/opus/"+strconv.Itoa(9000-d60LagSegments)+".m4s" {
		t.Fatalf("rewrite d60: %s", u)
	}
}

func TestReplaySourceMultiplies(t *testing.T) {
	entries := []LogEntry{{Offset: 0}, {Offset: time.Second}, {Offset: 2 * time.Second}}
	s := NewReplaySource(entries, 100, 2, 200*time.Millisecond, 7)
	n := 0
	var last time.Duration
	counts := map[int]int{}
	for {
		off, ok := s.Next()
		if !ok {
			break
		}
		if off < last {
			t.Fatalf("arrivals out of order: %v after %v", off, last)
		}
		last = off
		e, err := s.Entry(n)
		if err != nil {
			t.Fatal(err)
		}
		counts[int(e.Offset/time.Second)]++
		n++
	}
	if n != 300 || s.Total() != 300 {
		t.Fatalf("got %d arrivals", n)
	}
	for i := 0; i < 3; i++ {
		if counts[i] != 100 {
			t.Fatalf("entry %d emitted %d times", i, counts[i])
		}
	}
	if last > time.Second+200*time.Millisecond {
		t.Fatalf("speed 2 should finish by 1.2s, last %v", last)
	}
}

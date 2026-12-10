package hls

import (
	"strings"
	"testing"
	"time"
)

// Shaped like contracts/relay.md §4: two complete segments (parts listed), one in progress.
const live = `#EXTM3U
#EXT-X-VERSION:9
#EXT-X-TARGETDURATION:2
#EXT-X-PART-INF:PART-TARGET=0.4
#EXT-X-SERVER-CONTROL:CAN-BLOCK-RELOAD=YES,PART-HOLD-BACK=1.2
#EXT-X-MEDIA-SEQUENCE:882680000
#EXT-X-MAP:URI="opus/init.mp4"
#EXT-X-PROGRAM-DATE-TIME:2025-12-10T09:46:40.000Z
#EXT-X-PART:DURATION=0.4,URI="opus/882680000.0.m4s",INDEPENDENT=YES
#EXT-X-PART:DURATION=0.4,URI="opus/882680000.1.m4s",INDEPENDENT=YES
#EXT-X-PART:DURATION=0.4,URI="opus/882680000.2.m4s",INDEPENDENT=YES
#EXT-X-PART:DURATION=0.4,URI="opus/882680000.3.m4s",INDEPENDENT=YES
#EXT-X-PART:DURATION=0.4,URI="opus/882680000.4.m4s",INDEPENDENT=YES
#EXTINF:2.000,
opus/882680000.m4s
#EXT-X-PROGRAM-DATE-TIME:2025-12-10T09:46:42.000Z
#EXTINF:2.000,
opus/882680001.m4s
#EXT-X-PROGRAM-DATE-TIME:2025-12-10T09:46:44.000Z
#EXT-X-PART:DURATION=0.4,URI="opus/882680002.0.m4s",INDEPENDENT=YES
#EXT-X-PART:DURATION=0.4,URI="opus/882680002.1.m4s",INDEPENDENT=YES
#EXT-X-PRELOAD-HINT:TYPE=PART,URI="opus/882680002.2.m4s"
`

func TestParseLive(t *testing.T) {
	p, err := Parse(live)
	if err != nil {
		t.Fatal(err)
	}
	if p.TargetDuration != 2*time.Second || p.PartTarget != 400*time.Millisecond || !p.CanBlockReload ||
		p.PartHoldBack != 1200*time.Millisecond || p.MapURI != "opus/init.mp4" || p.Version != 9 {
		t.Fatalf("header: %+v", p)
	}
	if len(p.Segments) != 3 {
		t.Fatalf("%d segments, want 3", len(p.Segments))
	}
	s0, s1, s2 := p.Segments[0], p.Segments[1], p.Segments[2]
	if s0.MSN != 882680000 || !s0.Complete || len(s0.Parts) != 5 || s0.URI != "opus/882680000.m4s" || s0.Duration != 2*time.Second {
		t.Errorf("segment 0: %+v", s0)
	}
	if s1.MSN != 882680001 || len(s1.Parts) != 0 || !s1.PDT.Equal(time.Date(2025, 12, 10, 9, 46, 42, 0, time.UTC)) {
		t.Errorf("segment 1: %+v", s1)
	}
	if s2.MSN != 882680002 || s2.Complete || len(s2.Parts) != 2 || s2.Parts[1].Index != 1 || s2.Parts[1].MSN != 882680002 || !s2.Parts[1].Independent {
		t.Errorf("segment 2: %+v", s2)
	}
	if p.PreloadHint != "opus/882680002.2.m4s" {
		t.Errorf("hint %q", p.PreloadHint)
	}
	if msn, i := p.NextPart(); msn != 882680002 || i != 2 {
		t.Errorf("next part %d.%d", msn, i)
	}
	if n := len(p.Parts()); n != 7 {
		t.Errorf("%d parts, want 7", n)
	}
}

func TestNextPartAfterCompleteSegment(t *testing.T) {
	text := strings.Replace(live, "#EXT-X-PART:DURATION=0.4,URI=\"opus/882680002.0.m4s\",INDEPENDENT=YES\n#EXT-X-PART:DURATION=0.4,URI=\"opus/882680002.1.m4s\",INDEPENDENT=YES\n", "", 1)
	p, err := Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	if msn, i := p.NextPart(); msn != 882680002 || i != 0 {
		t.Errorf("next part %d.%d, want 882680002.0", msn, i)
	}
}

func TestParseErrors(t *testing.T) {
	for name, text := range map[string]string{
		"no header":       "#EXT-X-TARGETDURATION:2\n",
		"no target":       "#EXTM3U\n#EXTINF:2,\na.m4s\n",
		"uri without inf": "#EXTM3U\n#EXT-X-TARGETDURATION:2\na.m4s\n",
		"bad part":        "#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXT-X-PART:DURATION=x,URI=\"a\"\n",
		"delta update":    "#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXT-X-SKIP:SKIPPED-SEGMENTS=3\n",
	} {
		if _, err := Parse(text); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestAttrs(t *testing.T) {
	a := attrs(`TYPE=PART,URI="a,b.m4s",BYTERANGE-START=0`)
	if a["TYPE"] != "PART" || a["URI"] != "a,b.m4s" || a["BYTERANGE-START"] != "0" {
		t.Fatalf("%v", a)
	}
}

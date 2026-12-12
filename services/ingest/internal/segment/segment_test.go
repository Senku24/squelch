package segment

import (
	"testing"

	"github.com/squelch/squelch/packages/edgekit/backfill"
)

// fakeDec decodes a packet whose first byte is the level: 0 = quiet, 1 = loud.
type fakeDec struct{}

func (fakeDec) Decode(p []byte) ([]int16, error) {
	pcm := make([]int16, 320)
	amp := int16(30) // about -60 dBFS
	if p[0] == 1 {
		amp = 8000 // about -12 dBFS
	}
	for i := range pcm {
		if i%2 == 0 {
			pcm[i] = amp
		} else {
			pcm[i] = -amp
		}
	}
	return pcm, nil
}

func newFake() (Decoder, error) { return fakeDec{}, nil }

// frames builds a contiguous run from a pattern of (loud?, count) pairs.
func frames(seq0 uint32, t0 int64, pattern ...any) []backfill.Frame {
	var out []backfill.Frame
	for i := 0; i < len(pattern); i += 2 {
		loud := pattern[i].(bool)
		for range pattern[i+1].(int) {
			lv := byte(0)
			if loud {
				lv = 1
			}
			n := len(out)
			out = append(out, backfill.Frame{Seq: seq0 + uint32(n), StartMs: t0 + int64(n)*FrameMs, Opus: []byte{lv}})
		}
	}
	return out
}

func total(ps [][]backfill.Frame) int {
	n := 0
	for _, p := range ps {
		n += len(p)
	}
	return n
}

func TestSplit(t *testing.T) {
	cases := []struct {
		name  string
		in    []backfill.Frame
		sizes []int
	}{
		{"one call", frames(0, 0, true, 200), []int{200}},
		{"short pause stays", frames(0, 0, true, 100, false, 50, true, 100), []int{250}},
		{"long pause splits mid-gap", frames(0, 0, true, 100, false, 100, true, 100), []int{150, 150}},
		{"leading and trailing quiet kept", frames(0, 0, false, 80, true, 100, false, 80), []int{260}},
		{"hard cap", frames(0, 0, true, MaxFrames*2+10), []int{MaxFrames, MaxFrames, 10}},
		{"constant noise not split", frames(0, 0, false, 500), []int{500}},
	}
	for _, c := range cases {
		got := Split(c.in, newFake)
		if len(got) != len(c.sizes) {
			t.Fatalf("%s: %d pieces, want %d", c.name, len(got), len(c.sizes))
		}
		for i, p := range got {
			if len(p) != c.sizes[i] {
				t.Fatalf("%s: piece %d has %d frames, want %d", c.name, i, len(p), c.sizes[i])
			}
		}
		if total(got) != len(c.in) {
			t.Fatalf("%s: frames lost", c.name)
		}
	}
}

func TestDiscontinuitiesSplit(t *testing.T) {
	a := frames(0, 0, true, 10)
	b := frames(20, 1000, true, 10) // seq and time gap
	c := frames(30, 1200, true, 5)  // seq continues, time continues (b ends at 1200)
	got := Split(append(append(a, b...), c...), nil)
	if len(got) != 2 || len(got[0]) != 10 || len(got[1]) != 15 {
		t.Fatalf("pieces %v", [][]backfill.Frame(got))
	}
}

package squelch

import (
	"math"
	"math/rand"
	"testing"

	"github.com/squelch/squelch/packages/edgekit/proto"
	"github.com/squelch/squelch/services/edge/internal/config"
)

// signal generates 20 ms frames: hiss at -50 dBFS, with segments of louder content.
type signal struct {
	rng *rand.Rand
	ts  int64
	s   *Squelch
	ev  []Event
}

func newSignal(p config.Squelch) *signal {
	return &signal{rng: rand.New(rand.NewSource(1)), s: New(p)}
}

// run feeds ms of audio at level dBFS (noise if tone is false, a 1 kHz tone otherwise).
func (g *signal) run(ms int, level float64, tone bool) {
	amp := math.Pow(10, level/20) * 32767
	for t := 0; t < ms; t += FrameMs {
		pcm := make([]int16, 320)
		for i := range pcm {
			var v float64
			if tone {
				v = amp * math.Sqrt2 * math.Sin(2*math.Pi*1000*float64(g.ts*16+int64(i))/16000)
			} else {
				v = amp * g.rng.NormFloat64()
			}
			pcm[i] = int16(max(-32768, min(32767, v)))
		}
		g.s.Process(g.ts, pcm, func(e Event) { g.ev = append(g.ev, e) })
		g.ts += FrameMs
	}
}

type carrier struct {
	open, close int64
	frames      int
	reason      string
}

func (g *signal) carriers(t *testing.T) []carrier {
	t.Helper()
	var out []carrier
	var cur *carrier
	var last int64 = -1
	for _, e := range g.ev {
		switch e.Kind {
		case Open:
			if cur != nil {
				t.Fatal("open while open")
			}
			cur = &carrier{open: e.TsMs}
			last = e.TsMs - FrameMs
		case Frame:
			if cur == nil {
				t.Fatal("frame outside a carrier")
			}
			if e.TsMs != last+FrameMs {
				t.Fatalf("frames not contiguous: %d after %d", e.TsMs, last)
			}
			last = e.TsMs
			cur.frames++
		case Close:
			if cur == nil {
				t.Fatal("close without open")
			}
			cur.close, cur.reason = e.TsMs, e.Reason
			if e.TsMs < last+FrameMs {
				t.Fatalf("close at %d before the end of the last frame %d", e.TsMs, last+FrameMs)
			}
			out = append(out, *cur)
			cur = nil
		}
	}
	return out
}

func TestHysteresisHangAndPreRoll(t *testing.T) {
	g := newSignal(config.DefaultSquelch())
	g.run(2000, -50, false) // floor settles
	g.run(1000, -12, true)  // call 1 from 2000 ms
	g.run(200, -50, false)  // pause shorter than hang: same carrier
	g.run(500, -12, true)
	g.run(2000, -50, false)
	g.run(800, -12, true) // call 2 from 5700 ms
	g.run(400, -50, false)
	g.run(800, -12, true) // pause longer than hang: call 3 from 6900 ms
	g.run(2000, -50, false)

	cs := g.carriers(t)
	if len(cs) != 3 {
		t.Fatalf("%d carriers, want 3: %+v", len(cs), cs)
	}
	// Opens 40 ms (pre-roll) before the first loud frame; closes at the end of the last loud frame.
	want := []carrier{{1960, 3700, 0, proto.CloseSquelch}, {5660, 6500, 0, proto.CloseSquelch}, {6860, 7700, 0, proto.CloseSquelch}}
	for i, c := range cs {
		if c.open != want[i].open || c.close != want[i].close || c.reason != want[i].reason {
			t.Errorf("carrier %d: open %d close %d (%s), want %d..%d", i, c.open, c.close, c.reason, want[i].open, want[i].close)
		}
		if got := int64(c.frames) * FrameMs; got != c.close-c.open {
			t.Errorf("carrier %d: %d ms of frames for %d ms open", i, got, c.close-c.open)
		}
	}
	st := g.s.Stats()
	if st.Open || st.Stuck || st.NoiseFloorDBFS > -45 || st.NoiseFloorDBFS < -55 {
		t.Fatalf("stats %+v", st)
	}
}

func TestStuckCarrierForcedResquelch(t *testing.T) {
	p := config.DefaultSquelch()
	p.OffsetDecayS = 60
	g := newSignal(p)
	g.run(2000, -50, false)
	g.run(62_000, -18, false) // carrier noise stuck open from 2000 ms
	if st := g.s.Stats(); !st.Stuck || st.OffsetDB != 3 || st.ForcedResquelch != 1 || st.Open {
		t.Fatalf("after stuck: %+v", st)
	}
	g.run(28_000, -18, false) // still keyed for another 28 s: must not reopen
	cs := g.carriers(t)
	if len(cs) != 1 || cs[0].reason != proto.CloseForcedResquelch {
		t.Fatalf("carriers %+v, want one forced re-squelch", cs)
	}
	if d := cs[0].close - cs[0].open; d < 60_000 || d > 60_100 {
		t.Fatalf("forced after %d ms, want 60 s", d)
	}
	// The carrier stops; normal calls are heard again with the raised threshold.
	g.ev = nil
	g.run(3000, -50, false)
	g.run(1000, -12, true)
	g.run(1000, -50, false)
	if cs := g.carriers(t); len(cs) != 1 || cs[0].reason != proto.CloseSquelch {
		t.Fatalf("after recovery: %+v", cs)
	}
	if st := g.s.Stats(); !st.Stuck || st.OffsetDB != 3 {
		t.Fatalf("offset decayed too early: %+v", st)
	}
	g.run(30_000, -50, false) // decay window (60 s from the forced re-squelch) passes
	if st := g.s.Stats(); st.Stuck || st.OffsetDB != 0 {
		t.Fatalf("offset did not decay: %+v", st)
	}
}

func TestForceCommand(t *testing.T) {
	g := newSignal(config.DefaultSquelch())
	g.run(2000, -50, false)
	g.run(500, -12, true)
	g.s.Force(g.ts, proto.CloseCommand, func(e Event) { g.ev = append(g.ev, e) })
	cs := g.carriers(t)
	if len(cs) != 1 || cs[0].reason != proto.CloseCommand {
		t.Fatalf("carriers %+v", cs)
	}
	if st := g.s.Stats(); !st.Stuck || st.OffsetDB != 3 {
		t.Fatalf("stats %+v", st)
	}
	// Repeated forcing is capped.
	for i := 0; i < 10; i++ {
		g.s.Force(g.ts, proto.CloseCommand, func(Event) {})
	}
	if st := g.s.Stats(); st.OffsetDB != 15 {
		t.Fatalf("offset %v, want the 15 dB cap", st.OffsetDB)
	}
}

func TestIntervalDutyAndSNR(t *testing.T) {
	g := newSignal(config.DefaultSquelch())
	g.run(5000, -50, false)
	g.s.TakeInterval()
	g.run(2500, -50, false)
	g.run(2500, -14, true)
	st := g.s.TakeInterval()
	if st.Duty < 0.45 || st.Duty > 0.55 {
		t.Fatalf("duty %v, want ~0.5", st.Duty)
	}
	if st.SNRDB < 30 || st.SNRDB > 40 {
		t.Fatalf("snr %v, want ~36", st.SNRDB)
	}
	g.run(5000, -50, false)
	if st := g.s.TakeInterval(); st.SNRDB < 30 || st.Duty > 0.1 {
		t.Fatalf("quiet interval keeps the last carrier's snr: %+v", st)
	}
}

func TestPowerDBFS(t *testing.T) {
	if got := PowerDBFS(make([]int16, 320)); got != silenceDBFS {
		t.Fatalf("silence %v", got)
	}
	full := make([]int16, 320)
	for i := range full {
		full[i] = 32767
		if i%2 == 1 {
			full[i] = -32767
		}
	}
	if got := PowerDBFS(full); math.Abs(got) > 0.01 {
		t.Fatalf("full scale %v", got)
	}
}

package edgesim

import (
	"encoding/json"
	"io"
	"time"

	"github.com/squelch/squelch/packages/edgekit/proto"
	"github.com/squelch/squelch/tools/simulator/internal/timeline"
)

// Latency-harness beeps (WP5, contracts/relay.md §5). Every Beeps.Every the runner keys a short
// carrier on one feed carrying a pure tone whose frequency codes the beep index, and logs the
// edge timestamp of its first frame (air time). tools/latency detects the tone at a headless
// player and matches it back to the log.

// BeepClasses is how many distinct beep frequencies exist; beep i uses class i mod BeepClasses.
const BeepClasses = 8

// beepGapMs keeps beeps clear of scenario carriers on the same feed.
const beepGapMs = 300

// BeepHz is the tone frequency of beep i: 700 + 150·(i mod 8) Hz.
func BeepHz(i int) float64 { return 700 + 150*float64(i%BeepClasses) }

// Beeps configures beep injection.
type Beeps struct {
	Every   time.Duration         // scenario time between nominal beep slots
	FeedID  string                // feed carrying the beeps
	Packets [BeepClasses][][]byte // 20 ms Opus packets of the tone for each class
	Log     io.Writer             // one JSON line per beep whose first frame was sent live
}

// BeepRecord is one beep-log line.
type BeepRecord struct {
	I          int     `json:"i"`
	FeedID     string  `json:"feed_id"`
	FreqHz     float64 `json:"freq_hz"`
	AirMs      int64   `json:"air_ms"`       // start_ts_ms of the beep's first audio frame
	SentWallMs int64   `json:"sent_wall_ms"` // wall clock when that frame was written to the socket
}

// item is a timeline event, or a beep event when beep >= 0.
type item struct {
	timeline.Event
	beep  int
	first bool // first audio frame of the beep
}

// busyIntervals returns [open, close] spans of every carrier on feed in the timeline.
func busyIntervals(tl *timeline.Timeline, feed string) []window {
	var out []window
	var openAt int64 = -1
	for _, e := range tl.Events {
		if e.Feed != feed {
			continue
		}
		switch e.Kind {
		case timeline.Open:
			openAt = e.T
		case timeline.Close:
			if openAt >= 0 {
				out = append(out, window{openAt, e.T})
				openAt = -1
			}
		}
	}
	return out
}

// beepTimes places beeps for one loop. Nominal slots fall every everyMs on the continuous run
// clock (k·every for k ≥ 1); slots in [offset, offset+durMs) belong to this loop. A beep that
// would overlap a scenario carrier (± beepGapMs) is delayed until the carrier closes, and skipped
// if that pushes it past the next slot or the loop end. Returned times are loop-relative.
func beepTimes(busy []window, offset, durMs, everyMs, lenMs int64) []int64 {
	if everyMs <= 0 {
		return nil
	}
	var out []int64
	k := max(1, (offset+everyMs-1)/everyMs)
	for ; k*everyMs < offset+durMs; k++ {
		t := k*everyMs - offset
		for moved := true; moved; {
			moved = false
			for _, w := range busy {
				if t < w.to+beepGapMs && t+lenMs+beepGapMs > w.from {
					t, moved = w.to+beepGapMs, true
				}
			}
		}
		if t >= (k+1)*everyMs-offset || t+lenMs > durMs {
			continue
		}
		out = append(out, t)
	}
	return out
}

// loopItems merges the timeline with this loop's beeps, consuming beep indices.
func (r *runner) loopItems(offset int64) []item {
	b := r.opt.Beeps
	items := make([]item, 0, len(r.tl.Events))
	if b == nil {
		for _, e := range r.tl.Events {
			items = append(items, item{Event: e, beep: -1})
		}
		return items
	}
	if r.beepBusy == nil {
		r.beepBusy = busyIntervals(r.tl, b.FeedID)
	}
	lenMs := int64(len(b.Packets[0])) * 20
	var beeps []item
	for _, t := range beepTimes(r.beepBusy, offset, r.tl.DurationMs, b.Every.Milliseconds(), lenMs) {
		i := r.beepNext
		r.beepNext++
		pk := b.Packets[i%BeepClasses]
		beeps = append(beeps, item{Event: timeline.Event{T: t, Kind: timeline.Open, Feed: b.FeedID, RSSI: -50, Tx: -1}, beep: i})
		for k, p := range pk {
			beeps = append(beeps, item{Event: timeline.Event{T: t + int64(k)*20, Kind: timeline.Audio, Feed: b.FeedID, Packet: p, Tx: -1}, beep: i, first: k == 0})
		}
		beeps = append(beeps, item{Event: timeline.Event{T: t + int64(len(pk))*20, Kind: timeline.Close, Feed: b.FeedID, Reason: proto.CloseSquelch, Tx: -1}, beep: i})
	}
	bi := 0
	for _, e := range r.tl.Events {
		for bi < len(beeps) && beeps[bi].T <= e.T {
			items = append(items, beeps[bi])
			bi++
		}
		items = append(items, item{Event: e, beep: -1})
	}
	return append(items, beeps[bi:]...)
}

func (r *runner) logBeep(it item, ts int64) {
	b := r.opt.Beeps
	r.mu.Lock()
	r.stats.Beeps++
	r.mu.Unlock()
	if b.Log == nil {
		return
	}
	rec := BeepRecord{I: it.beep, FeedID: b.FeedID, FreqHz: BeepHz(it.beep), AirMs: ts, SentWallMs: time.Now().UnixMilli()}
	if err := json.NewEncoder(b.Log).Encode(rec); err != nil {
		r.opt.Logf("simulator: beep log: %v", err)
	}
}

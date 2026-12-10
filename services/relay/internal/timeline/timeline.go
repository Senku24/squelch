// Package timeline places live Opus frames on a feed's wall-clock media timeline
// (contracts/relay.md §3). Media time is unix ms, cut into 20 ms slots, 400 ms parts and 2 s
// segments. A carrier's first frame goes in the first free slot at or after arrival + jitter;
// later frames follow contiguously; a frame whose slot was already published re-anchors the
// carrier the same way. Slots nobody filled are published as silence (nil packets).
//
// Timeline is not safe for concurrent use; the packager serialises access.
package timeline

const (
	SlotMs          = 20
	PartMs          = 400
	SegmentMs       = 2000
	SlotsPerPart    = PartMs / SlotMs
	PartsPerSegment = SegmentMs / PartMs
)

// Config tunes placement.
type Config struct {
	JitterMs   int64 // 200 per the contract
	MaxAheadMs int64 // frames placed further than this past arrival+jitter are dropped (runaway sender)
	BacklogMs  int64 // publishing more than this behind the wall clock skips ahead (stalled process)
}

// Result of Push.
type Result int

const (
	Placed     Result = iota
	Reanchored        // the frame was late: its slot was already published
	DroppedAhead
)

// Part is a published part: SlotsPerPart packets, nil where silence goes.
type Part struct {
	Index   int64 // global part index = start ms / PartMs
	Packets [][]byte
	Silence int
}

// StartMs is the part's media start time.
func (p Part) StartMs() int64 { return p.Index * PartMs }

// Timeline is one feed's timeline.
type Timeline struct {
	cfg       Config
	published int64 // first unpublished slot; slots below are final (always part aligned)
	nextFree  int64 // first slot not yet taken by a frame (>= published)
	next      int64 // slot of the current carrier's next frame, -1 if not anchored
	pending   map[int64][]byte
}

// New starts a timeline at the first segment boundary at or after nowMs.
func New(cfg Config, nowMs int64) *Timeline {
	start := ceilDiv(nowMs, SegmentMs) * SegmentMs / SlotMs
	return &Timeline{cfg: cfg, published: start, nextFree: start, next: -1, pending: map[int64][]byte{}}
}

// Open starts a new carrier: its next frame anchors afresh.
func (t *Timeline) Open() { t.next = -1 }

// Close ends the current carrier (also called on upstream disconnect).
func (t *Timeline) Close() { t.next = -1 }

// Push places one 20 ms packet that arrived at arrivalMs.
func (t *Timeline) Push(pkt []byte, arrivalMs int64) (slot int64, r Result) {
	target := ceilDiv(arrivalMs+t.cfg.JitterMs, SlotMs)
	earliest := max(target, t.nextFree, t.published)
	slot, r = t.next, Placed
	switch {
	case slot < 0:
		slot = earliest
	case slot < t.published:
		slot, r = earliest, Reanchored
	}
	if t.cfg.MaxAheadMs > 0 && (slot-target)*SlotMs > t.cfg.MaxAheadMs {
		return slot, DroppedAhead
	}
	t.pending[slot] = pkt
	t.next = slot + 1
	t.nextFree = max(t.nextFree, slot+1)
	return slot, r
}

// NextPart is the index of the next part to publish.
func (t *Timeline) NextPart() int64 { return t.published / SlotsPerPart }

// Advance publishes every part whose end + jitter is at or before nowMs. skipped is true when
// the timeline jumped forward because it fell more than BacklogMs behind (a discontinuity).
func (t *Timeline) Advance(nowMs int64) (parts []Part, skipped bool) {
	if t.cfg.BacklogMs > 0 && nowMs-t.cfg.JitterMs-t.published*SlotMs > t.cfg.BacklogMs {
		to := ceilDiv(nowMs-t.cfg.JitterMs-t.cfg.BacklogMs, SegmentMs) * SegmentMs / SlotMs
		for s := range t.pending {
			if s < to {
				delete(t.pending, s)
			}
		}
		t.published = to
		t.nextFree = max(t.nextFree, to)
		skipped = true
	}
	for (t.published+SlotsPerPart)*SlotMs+t.cfg.JitterMs <= nowMs {
		p := Part{Index: t.published / SlotsPerPart, Packets: make([][]byte, SlotsPerPart)}
		for i := range SlotsPerPart {
			s := t.published + int64(i)
			if pkt, ok := t.pending[s]; ok {
				p.Packets[i] = pkt
				delete(t.pending, s)
			} else {
				p.Silence++
			}
		}
		t.published += SlotsPerPart
		t.nextFree = max(t.nextFree, t.published)
		parts = append(parts, p)
	}
	return parts, skipped
}

func ceilDiv(a, b int64) int64 {
	q := a / b
	if a%b != 0 && (a > 0) == (b > 0) {
		q++
	}
	return q
}

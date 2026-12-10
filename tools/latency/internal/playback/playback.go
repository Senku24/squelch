// Package playback models when a live player renders each media sample. Playback starts once
// StartBuffer of media is buffered from the start position (the player starts PART-HOLD-BACK
// behind the live edge), then advances at real time. When the play head reaches the end of the
// buffered media the player stalls (rebuffers) until ResumeBuffer is buffered again; stalls
// shift every later sample. There is no catch-up (no playback-rate change).
//
// All methods take the wall time explicitly, so the model is deterministic under test.
package playback

import "time"

// Stall is one rebuffering interval.
type Stall struct {
	Start time.Time     `json:"start"`
	End   time.Time     `json:"end"` // zero while ongoing
	Media time.Duration `json:"-"`   // media position where playback stopped
}

// Duration of the stall (0 while ongoing).
func (s Stall) Duration() time.Duration {
	if s.End.IsZero() {
		return 0
	}
	return s.End.Sub(s.Start)
}

type span struct {
	from, to time.Duration // media; to < 0 while open
	wall     time.Time     // when `from` was rendered
}

// Status of a sample's ear time.
type Status int

const (
	Pending Status = iota // not rendered yet
	Heard                 // rendered at the returned time
	Never                 // before the start position: never rendered
)

// Model is a playback clock. Not safe for concurrent use.
type Model struct {
	StartBuffer  time.Duration
	ResumeBuffer time.Duration

	started bool          // a start position exists
	playing bool          //
	head    time.Duration // media position at anchor (playing) or where it waits (stalled)
	anchor  time.Time     // wall time at head while playing
	end     time.Duration // end of buffered media
	last    time.Time     // latest Advance
	spans   []span
	stalls  []Stall
	gaps    int
}

// Push records that media [from, to) became playable at now. The first push sets the start
// position. Media that skips ahead of the buffer end counts as a gap and is played through.
func (m *Model) Push(now time.Time, from, to time.Duration) {
	m.Advance(now)
	if !m.started {
		m.started, m.head, m.end = true, from, from
	}
	if from > m.end {
		m.gaps++
	}
	if to > m.end {
		m.end = to
	}
	m.Advance(now)
}

// Advance moves the clock to now: detects stalls, and starts or resumes playback.
func (m *Model) Advance(now time.Time) {
	if now.After(m.last) {
		m.last = now
	}
	if !m.started {
		return
	}
	if m.playing {
		if pos := m.head + now.Sub(m.anchor); pos > m.end {
			at := m.anchor.Add(m.end - m.head)
			m.spans[len(m.spans)-1].to = m.end
			m.stalls = append(m.stalls, Stall{Start: at, Media: m.end})
			m.playing, m.head = false, m.end
		}
	}
	if !m.playing {
		need := m.StartBuffer
		if len(m.spans) > 0 {
			need = m.ResumeBuffer
		}
		if m.end-m.head >= need {
			if n := len(m.stalls); n > 0 && m.stalls[n-1].End.IsZero() {
				m.stalls[n-1].End = now
			}
			m.playing, m.anchor = true, now
			m.spans = append(m.spans, span{from: m.head, to: -1, wall: now})
		}
	}
}

// EarTime returns when the sample at media time t is rendered, as of the latest Advance.
func (m *Model) EarTime(t time.Duration) (time.Time, Status) {
	switch {
	case !m.started:
		return time.Time{}, Pending
	case len(m.spans) == 0:
		if t < m.head {
			return time.Time{}, Never
		}
		return time.Time{}, Pending
	case t < m.spans[0].from:
		return time.Time{}, Never
	}
	for _, s := range m.spans {
		to := s.to
		if to < 0 {
			to = m.head + m.last.Sub(m.anchor)
			if to > m.end {
				to = m.end
			}
		}
		if t >= s.from && t < to {
			return s.wall.Add(t - s.from), Heard
		}
	}
	return time.Time{}, Pending
}

// Start returns the wall and media time playback first started.
func (m *Model) Start() (wall time.Time, media time.Duration, ok bool) {
	if len(m.spans) == 0 {
		return time.Time{}, 0, false
	}
	return m.spans[0].wall, m.spans[0].from, true
}

// Stalls returns the rebuffering intervals so far.
func (m *Model) Stalls() []Stall { return append([]Stall(nil), m.stalls...) }

// Gaps counts media discontinuities played through.
func (m *Model) Gaps() int { return m.gaps }

// Buffered returns the media buffered ahead of the play head at the latest Advance.
func (m *Model) Buffered() time.Duration {
	pos := m.head
	if m.playing {
		pos += m.last.Sub(m.anchor)
	}
	return max(0, m.end-pos)
}

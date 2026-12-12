// Package squelch detects carriers in 20 ms PCM frames: an adaptive noise floor, open/close
// thresholds with hysteresis, hang time, pre-roll, and stuck-carrier protection
// (contracts/edge-protocol.md "Squelch").
//
// Time is the caller's sample clock (frame start times), never the wall clock, so behaviour is
// identical in real time and in faster-than-real-time tests.
package squelch

import (
	"math"
	"sync"

	"github.com/squelch/squelch/packages/edgekit/proto"
	"github.com/squelch/squelch/services/edge/internal/config"
)

// FrameMs is the frame duration the squelch works in.
const FrameMs = 20

const (
	floorMinDBFS = -100.0
	silenceDBFS  = -120.0
	floorDown    = 0.25        // fast: the floor drops within ~100 ms when the band goes quiet
	floorUp      = 1.0 / 250.0 // slow: ~5 s time constant upwards
)

// Kind is an event kind.
type Kind int

const (
	Open  Kind = iota // carrier opened; TsMs = start of the first frame (pre-roll included)
	Frame             // one frame of the carrier; TsMs = frame start
	Close             // carrier closed; TsMs = end of the last frame emitted
)

// Event is emitted by Process and Force.
type Event struct {
	Kind   Kind
	TsMs   int64
	PCM    []int16 // Frame only; owned by the receiver
	RSSI   float64 // Open only: dBFS of the opening frames
	Reason string  // Close only: proto.CloseSquelch | CloseForcedResquelch | CloseCommand
}

type frame struct {
	ts  int64
	pcm []int16
	db  float64
}

// Stats is the squelch state for health reporting.
type Stats struct {
	Open            bool
	NoiseFloorDBFS  float64
	OffsetDB        float64
	Stuck           bool
	Duty            float64 // fraction of frames open since the last TakeInterval
	SNRDB           float64 // carrier power over the floor (last carrier if none in the interval)
	ForcedResquelch int     // total forced re-squelches (stuck or command)
}

// Squelch is one feed's carrier detector. Process and Force must be called from one goroutine;
// Stats/TakeInterval/SetParams may be called from others.
type Squelch struct {
	mu sync.Mutex
	p  config.Squelch

	floor     float64
	floorInit bool
	offset    float64
	stuck     bool
	lastStep  int64 // ts of the last forced re-squelch or offset decay step

	open       bool
	openTs     int64
	lastAbove  int64 // end of the last frame at or above the close threshold
	attack     int
	preroll    []frame // closed: recent frames (pre-roll + attack)
	hold       []frame // open: frames below the close threshold, within hang time
	attackPeak float64
	lastDB     float64

	// interval counters
	frames, openFrames int
	powSum             float64
	powN               int
	lastSNR            float64
	forced             int
}

// New creates a squelch with parameters p.
func New(p config.Squelch) *Squelch { return &Squelch{p: p} }

// SetParams replaces the thresholds (welcome config, set_squelch command).
func (s *Squelch) SetParams(p config.Squelch) {
	s.mu.Lock()
	s.p = p
	s.mu.Unlock()
}

// Params returns the current parameters.
func (s *Squelch) Params() config.Squelch {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.p
}

// PowerDBFS is the RMS level of pcm in dBFS.
func PowerDBFS(pcm []int16) float64 {
	if len(pcm) == 0 {
		return silenceDBFS
	}
	var sum float64
	for _, v := range pcm {
		x := float64(v) / 32768
		sum += x * x
	}
	ms := sum / float64(len(pcm))
	if ms <= 0 {
		return silenceDBFS
	}
	return max(10*math.Log10(ms), silenceDBFS)
}

// Process handles one 20 ms frame starting at tsMs and emits events in order.
func (s *Squelch) Process(tsMs int64, pcm []int16, emit func(Event)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db := PowerDBFS(pcm)
	f := frame{ts: tsMs, pcm: append([]int16(nil), pcm...), db: db}
	if !s.floorInit {
		s.floor, s.floorInit = max(db, floorMinDBFS), true
	}
	s.lastDB = db
	s.decayOffset(tsMs)
	s.frames++
	openAt := s.floor + s.p.OpenAboveNoiseDB + s.offset
	closeAt := s.floor + s.p.CloseAboveNoiseDB + s.offset

	if !s.open {
		s.preroll = append(s.preroll, f)
		if keep := s.p.PreRollMs/FrameMs + s.p.AttackFrames; len(s.preroll) > keep {
			s.preroll = s.preroll[len(s.preroll)-keep:]
		}
		if db > openAt {
			s.attack++
			s.attackPeak = max(s.attackPeak, db)
			if s.attack >= s.p.AttackFrames {
				s.openCarrier(emit)
			}
			return
		}
		s.attack, s.attackPeak = 0, silenceDBFS
		s.adaptFloor(db)
		return
	}

	s.openFrames++
	if db >= closeAt {
		for _, h := range s.hold {
			s.emitFrame(h, emit)
		}
		s.hold = s.hold[:0]
		s.emitFrame(f, emit)
		s.lastAbove = tsMs + FrameMs
	} else {
		s.hold = append(s.hold, f)
		if len(s.hold)*FrameMs >= s.p.HangMs {
			s.closeCarrier(s.lastAbove, proto.CloseSquelch, emit)
			return
		}
	}
	if float64(tsMs+FrameMs-s.openTs) >= s.p.StuckAfterS*1000 {
		s.force(tsMs+FrameMs, proto.CloseForcedResquelch, db, emit)
	}
}

// Force re-squelches now (resquelch command): closes an open carrier with reason, raises the
// threshold by one step and re-estimates the floor at the current level.
func (s *Squelch) Force(tsMs int64, reason string, emit func(Event)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	level := s.lastDB
	if !s.floorInit {
		level = floorMinDBFS
	}
	s.force(tsMs, reason, level, emit)
}

func (s *Squelch) force(endTs int64, reason string, level float64, emit func(Event)) {
	if s.open {
		for _, h := range s.hold {
			s.emitFrame(h, emit)
		}
		s.hold = s.hold[:0]
		end := endTs
		if s.lastAbove > end {
			end = s.lastAbove
		}
		s.closeCarrier(end, reason, emit)
	}
	s.offset = min(s.offset+s.p.ResquelchStepDB, s.p.MaxOffsetDB)
	s.stuck = true
	s.lastStep = endTs
	s.forced++
	// Whatever is on the channel now is treated as noise, so a stuck carrier cannot reopen.
	s.floor = max(level, floorMinDBFS)
	s.preroll, s.attack, s.attackPeak = s.preroll[:0], 0, silenceDBFS
}

func (s *Squelch) decayOffset(ts int64) {
	if s.offset <= 0 || s.p.OffsetDecayS <= 0 || float64(ts-s.lastStep) < s.p.OffsetDecayS*1000 {
		return
	}
	s.offset -= s.p.ResquelchStepDB
	s.lastStep = ts
	if s.offset <= 0 {
		s.offset, s.stuck = 0, false
	}
}

func (s *Squelch) adaptFloor(db float64) {
	if db < s.floor {
		s.floor += floorDown * (db - s.floor)
	} else {
		s.floor += floorUp * (db - s.floor)
	}
	s.floor = max(s.floor, floorMinDBFS)
}

func (s *Squelch) openCarrier(emit func(Event)) {
	s.open = true
	s.openTs = s.preroll[0].ts
	s.lastAbove = s.preroll[len(s.preroll)-1].ts + FrameMs
	emit(Event{Kind: Open, TsMs: s.openTs, RSSI: s.attackPeak})
	for _, f := range s.preroll {
		s.emitFrame(f, emit)
	}
	s.openFrames += len(s.preroll)
	s.preroll = s.preroll[:0]
	s.attack = 0
}

func (s *Squelch) emitFrame(f frame, emit func(Event)) {
	s.powSum += f.db
	s.powN++
	emit(Event{Kind: Frame, TsMs: f.ts, PCM: f.pcm})
}

func (s *Squelch) closeCarrier(endTs int64, reason string, emit func(Event)) {
	emit(Event{Kind: Close, TsMs: endTs, Reason: reason})
	s.open = false
	// Frames held in the hang window become the next pre-roll.
	s.preroll = append(s.preroll[:0], s.hold...)
	s.hold = s.hold[:0]
	s.attack, s.attackPeak = 0, silenceDBFS
}

// Reset drops an open carrier without emitting events (the input restarted) and clears
// buffered frames. The noise floor and offset are kept.
func (s *Squelch) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.open = false
	s.preroll, s.hold = s.preroll[:0], s.hold[:0]
	s.attack, s.attackPeak = 0, silenceDBFS
}

// Stats returns the current state without resetting interval counters.
func (s *Squelch) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats()
}

func (s *Squelch) stats() Stats {
	st := Stats{Open: s.open, NoiseFloorDBFS: s.floor, OffsetDB: s.offset, Stuck: s.stuck, SNRDB: s.lastSNR, ForcedResquelch: s.forced}
	if s.frames > 0 {
		st.Duty = float64(s.openFrames) / float64(s.frames)
	}
	if s.powN > 0 {
		st.SNRDB = s.powSum/float64(s.powN) - s.floor
	}
	return st
}

// TakeInterval returns Stats and starts a new health interval.
func (s *Squelch) TakeInterval() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.stats()
	if s.powN > 0 {
		s.lastSNR = st.SNRDB
	}
	s.frames, s.openFrames, s.powSum, s.powN = 0, 0, 0, 0
	return st
}

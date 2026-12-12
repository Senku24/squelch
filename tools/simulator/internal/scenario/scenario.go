// Package scenario loads and validates simulator scenario files (tools/simulator/scenarios/*.yaml).
package scenario

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/squelch/squelch/packages/edgekit/devpki"
)

// Scenario is one replayable receiver session.
type Scenario struct {
	Name          string         `yaml:"name"`
	Description   string         `yaml:"description"`
	DurationS     float64        `yaml:"duration_s"`
	Receiver      string         `yaml:"receiver"` // site name in devpki.Receivers / db seed
	Airport       string         `yaml:"airport"`
	Feeds         []Feed         `yaml:"feeds"`
	Transmissions []Transmission `yaml:"transmissions"`
	Aircraft      []Aircraft     `yaml:"aircraft"`
	Faults        []Fault        `yaml:"faults"`
	Expect        Expect         `yaml:"expect"`

	Dir string `yaml:"-"` // directory of the scenario file; audio paths resolve against it
}

// Feed is one frequency on the receiver (ids match db/seed/dev.sql).
type Feed struct {
	ID           string `yaml:"id"`
	Label        string `yaml:"label"`
	FrequencyKHz int    `yaml:"frequency_khz"`
}

// Transmission is one keyed-up radio call.
type Transmission struct {
	At       float64 `yaml:"at"`        // seconds from scenario start
	Feed     string  `yaml:"feed"`      // feed label
	Speaker  string  `yaml:"speaker"`   // atc | pilot
	Callsign string  `yaml:"callsign"`  // pilot: the talking aircraft (ground truth); atc: the addressed aircraft
	Text     string  `yaml:"text"`      // spoken form, as a controller or pilot says it; with audio, the transcript truth
	Audio    string  `yaml:"audio"`     // instead of TTS: a recorded file (our own receivers or TTS), relative to the scenario
	AudioRaw bool    `yaml:"audio_raw"` // the recording is already airband audio: skip the radio chain
	Voice    string  `yaml:"voice"`     // abstract voice: atc1, atc2, pilot1..pilot4
	ToneHz   float64 `yaml:"tone_hz"`   // instead of text: a test tone (latency harness)
	ToneS    float64 `yaml:"tone_s"`
}

// Aircraft has a track of waypoints, linearly interpolated at 1 Hz.
type Aircraft struct {
	Icao24   string     `yaml:"icao24"`
	Callsign string     `yaml:"callsign"`
	TypeCode string     `yaml:"type_code"`
	Category string     `yaml:"category"`
	Track    []Waypoint `yaml:"track"`
}

// Waypoint is a position at time T (seconds).
type Waypoint struct {
	T        float64  `yaml:"t"`
	Lat      float64  `yaml:"lat"`
	Lon      float64  `yaml:"lon"`
	AltFt    *int     `yaml:"alt_ft"`
	GsKt     *float64 `yaml:"gs_kt"`
	OnGround bool     `yaml:"on_ground"`
	Squawk   string   `yaml:"squawk"`
}

// Fault kinds.
const (
	FaultDrop         = "drop"          // receiver loses its uplink for duration_s, then reconnects and backfills
	FaultStuckCarrier = "stuck_carrier" // a carrier that never drops; the edge force-re-squelches at 60 s
)

// StuckLimitS is the contract's stuck-squelch limit.
const StuckLimitS = 60

// Fault is an injected failure.
type Fault struct {
	At        float64 `yaml:"at"`
	Kind      string  `yaml:"kind"`
	DurationS float64 `yaml:"duration_s"`
	Feed      string  `yaml:"feed"`
}

// Expect lists scenario-specific assertions checked by `simulator e2e` against the sink report.
// Frame-level completeness (every frame sent arrives, backfill covers every buffered frame) is
// always checked and need not be listed.
type Expect struct {
	Sessions         int      `yaml:"sessions"`          // connections; 1 + number of drops
	ForcedResquelch  int      `yaml:"forced_resquelch"`  // carrier_close reason forced_resquelch
	StuckReported    bool     `yaml:"stuck_reported"`    // health stuck_squelch seen
	MinBackfills     int      `yaml:"min_backfills"`     // verified backfill uploads
	Squawks          []string `yaml:"squawks"`           // squawk codes that must appear in ADS-B
	Aircraft         int      `yaml:"aircraft"`          // distinct icao24 seen
	MinTransmissions int      `yaml:"min_transmissions"` // closed carriers received live
}

var (
	uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	icaoRe = regexp.MustCompile(`^[0-9a-f]{6}$`)
)

// Load reads and validates a scenario file.
func Load(path string) (*Scenario, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var s Scenario
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	s.Dir = filepath.Dir(path)
	if want := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)); s.Name != want {
		return nil, fmt.Errorf("%s: name %q must match the file name %q", path, s.Name, want)
	}
	if err := s.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	sort.SliceStable(s.Transmissions, func(i, j int) bool { return s.Transmissions[i].At < s.Transmissions[j].At })
	return &s, nil
}

// FeedByLabel returns the feed with the label.
func (s *Scenario) FeedByLabel(label string) (Feed, bool) {
	for _, f := range s.Feeds {
		if f.Label == label {
			return f, true
		}
	}
	return Feed{}, false
}

// AircraftByCallsign returns the aircraft with the callsign.
func (s *Scenario) AircraftByCallsign(cs string) (Aircraft, bool) {
	for _, a := range s.Aircraft {
		if a.Callsign == cs {
			return a, true
		}
	}
	return Aircraft{}, false
}

// ReceiverID is the receiver uuid for the scenario's site.
func (s *Scenario) ReceiverID() string { return devpki.Receivers[s.Receiver] }

// Validate checks the scenario for authoring errors.
func (s *Scenario) Validate() error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if s.DurationS <= 0 {
		bad("duration_s must be > 0")
	}
	if _, ok := devpki.Receivers[s.Receiver]; !ok {
		bad("receiver %q is not a dev receiver (see packages/edgekit/devpki)", s.Receiver)
	}
	if len(s.Feeds) == 0 {
		bad("at least one feed is required")
	}
	labels := map[string]bool{}
	for _, f := range s.Feeds {
		if !uuidRe.MatchString(f.ID) {
			bad("feed %q: id %q is not a lower-case uuid", f.Label, f.ID)
		}
		if f.Label == "" || labels[f.Label] {
			bad("feed labels must be unique and non-empty (%q)", f.Label)
		}
		labels[f.Label] = true
		if f.FrequencyKHz < 108000 || f.FrequencyKHz > 137000 {
			bad("feed %q: frequency %d kHz outside the airband", f.Label, f.FrequencyKHz)
		}
	}
	callsigns := map[string]bool{}
	for i, a := range s.Aircraft {
		if !icaoRe.MatchString(a.Icao24) {
			bad("aircraft %d: icao24 %q must be 6 lower-case hex digits", i, a.Icao24)
		}
		if a.Callsign == "" || callsigns[a.Callsign] {
			bad("aircraft %d: callsign must be unique and non-empty (%q)", i, a.Callsign)
		}
		callsigns[a.Callsign] = true
		if len(a.Track) == 0 {
			bad("aircraft %s: track needs at least one waypoint", a.Callsign)
		}
		for j, w := range a.Track {
			if j > 0 && w.T <= a.Track[j-1].T {
				bad("aircraft %s: waypoint times must increase (t=%v)", a.Callsign, w.T)
			}
			if math.Abs(w.Lat) > 90 || math.Abs(w.Lon) > 180 {
				bad("aircraft %s: waypoint %d out of range", a.Callsign, j)
			}
		}
	}
	for i, t := range s.Transmissions {
		where := fmt.Sprintf("transmission %d (at %.1fs)", i, t.At)
		if _, ok := s.FeedByLabel(t.Feed); !ok {
			bad("%s: unknown feed %q", where, t.Feed)
		}
		if t.At < 0 || t.At >= s.DurationS {
			bad("%s: outside the scenario duration", where)
		}
		switch t.Speaker {
		case "atc", "pilot":
		default:
			bad("%s: speaker must be atc or pilot", where)
		}
		switch {
		case t.ToneHz != 0 && (t.Text != "" || t.Audio != ""):
			bad("%s: tone_hz excludes text and audio", where)
		case t.ToneHz == 0 && t.Text == "" && t.Audio == "":
			bad("%s: set text (TTS), audio (recording) or tone_hz", where)
		}
		if t.AudioRaw && t.Audio == "" {
			bad("%s: audio_raw needs audio", where)
		}
		if t.Audio != "" {
			if filepath.IsAbs(t.Audio) || strings.Contains(filepath.ToSlash(t.Audio), "..") {
				bad("%s: audio must be a relative path inside the scenario directory", where)
			} else if s.Dir != "" {
				if _, err := os.Stat(filepath.Join(s.Dir, t.Audio)); err != nil {
					bad("%s: audio file: %v", where, err)
				}
			}
		}
		if t.ToneHz != 0 && t.ToneS <= 0 {
			bad("%s: tone_s must be > 0", where)
		}
		if t.Speaker == "pilot" && t.ToneHz == 0 {
			if t.Callsign == "" {
				bad("%s: pilot transmissions need the talking aircraft's callsign (ground truth)", where)
			} else if len(s.Aircraft) > 0 && !callsigns[t.Callsign] {
				bad("%s: callsign %q has no aircraft", where, t.Callsign)
			}
		}
	}
	for i, f := range s.Faults {
		where := fmt.Sprintf("fault %d (%s at %.1fs)", i, f.Kind, f.At)
		if f.At < 0 || f.At+f.DurationS > s.DurationS {
			bad("%s: must lie inside the scenario", where)
		}
		if f.DurationS <= 0 {
			bad("%s: duration_s must be > 0", where)
		}
		switch f.Kind {
		case FaultDrop:
		case FaultStuckCarrier:
			if _, ok := s.FeedByLabel(f.Feed); !ok {
				bad("%s: unknown feed %q", where, f.Feed)
			}
			end := f.At + math.Min(f.DurationS, StuckLimitS) + 1
			for _, t := range s.Transmissions {
				if t.Feed == f.Feed && t.At >= f.At-0.5 && t.At < end {
					bad("%s: transmission at %.1fs on the same feed is inside the stuck carrier", where, t.At)
				}
			}
		default:
			bad("%s: unknown kind", where)
		}
	}
	return errors.Join(errs...)
}

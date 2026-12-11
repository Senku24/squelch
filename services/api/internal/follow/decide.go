package follow

import (
	"math"
	"time"
)

// Position is the latest fused position the decision needs.
type Position struct {
	Icao24   string
	Ts       time.Time
	Lat, Lon float64
	AltFt    int // MSL
	HasAlt   bool
	GsKt     float64
	TrackDeg float64
	HasTrack bool
	VrateFpm int
	OnGround bool
	Phase    string
	Callsign string // normalised (NormalizeCallsign)
}

// Decision is the controlling facility for a position and the feed that carries it.
type Decision struct {
	Facility *Facility
	Sector   string
	Role     string // ground | tower | approach | center
	Feed     *Feed  // nil: the controlling frequency is not carried (gap)
	Covered  bool   // false: no facility in our data controls this position
	Label    string // to_label: feed label, or facility/sector with its frequency when not carried
	FreqKHz  int    // known frequency of the controlling position (0 unknown)
}

// Key identifies a decision for hysteresis: the tuned feed, or the uncarried position.
func (d Decision) Key() string {
	switch {
	case d.Feed != nil:
		return "feed:" + d.Feed.ID
	case !d.Covered:
		return "none"
	case d.Facility != nil:
		return "gap:" + d.Facility.ID + ":" + d.Sector
	}
	return "gap"
}

var towerPhases = map[string]bool{"takeoff": true, "approach": true, "landing": true}

func (f *Facility) onSurface(lat, lon float64) bool {
	if len(f.Surface) >= 3 {
		return InRing(f.Surface, lat, lon)
	}
	return f.HasPoint && DistanceNM(lat, lon, f.Lat, f.Lon) <= f.SurfaceRadiusNM
}

// Controlling implements docs/BUSINESS_LOGIC.md §2.1.
func (x *Index) Controlling(p Position) Decision {
	if p.OnGround {
		for _, f := range x.Facilities {
			if f.Kind != "airport" || !f.onSurface(p.Lat, p.Lon) {
				continue
			}
			if fd := x.feedOfKind(f.ID, "ground", "ramp", "tower"); fd != nil {
				return Decision{Facility: f, Role: fd.Kind, Feed: fd, Covered: true, Label: fd.Label, FreqKHz: fd.KHz}
			}
			return x.uncarried(f, "", "ground")
		}
		return Decision{}
	}
	// Tower: within the tower radius, below the tower ceiling, on takeoff, final or landing.
	var best *Facility
	bestD := math.MaxFloat64
	for _, f := range x.Facilities {
		if f.Kind != "airport" || !f.HasPoint {
			continue
		}
		d := DistanceNM(p.Lat, p.Lon, f.Lat, f.Lon)
		agl := p.AltFt - f.ElevationFt
		if d <= f.TowerRadiusNM && d < bestD && (!p.HasAlt || agl < f.TowerCeilingAGL) && towerPhases[p.Phase] {
			best, bestD = f, d
		}
	}
	if best != nil {
		if fd := x.feedOfKind(best.ID, "tower"); fd != nil {
			return Decision{Facility: best, Role: "tower", Feed: fd, Covered: true, Label: fd.Label, FreqKHz: fd.KHz}
		}
		return x.uncarried(best, "", "tower")
	}
	// TRACON sectors, then ARTCC/ACC sectors: the smallest containing sector wins.
	alt := p.AltFt
	if !p.HasAlt {
		alt = 10000
	}
	for _, kinds := range [][]string{{"tracon"}, {"artcc", "acc"}} {
		var bf *Facility
		var bs *Sector
		for _, f := range x.Facilities {
			if !in(f.Kind, kinds) {
				continue
			}
			for i := range f.Sectors {
				s := &f.Sectors[i]
				if s.contains(p.Lat, p.Lon, alt) && (bs == nil || s.area < bs.area) {
					bf, bs = f, s
				}
			}
		}
		if bs != nil {
			return x.sectorDecision(bf, bs)
		}
	}
	return Decision{}
}

func in(s string, list []string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func (x *Index) sectorDecision(f *Facility, s *Sector) Decision {
	role := s.FeedKind
	if role == "" {
		role = defaultFeedKind(f.Kind)
	}
	if s.FreqKHz > 0 {
		if fd := x.feedOnFreq(f.ID, s.FreqKHz); fd != nil {
			return Decision{Facility: f, Sector: s.Name, Role: role, Feed: fd, Covered: true, Label: fd.Label, FreqKHz: fd.KHz}
		}
		return Decision{Facility: f, Sector: s.Name, Role: role, Covered: true, Label: s.Name + " " + FormatMHz(s.FreqKHz), FreqKHz: s.FreqKHz}
	}
	if fd := x.feedOfKind(f.ID, role); fd != nil {
		return Decision{Facility: f, Sector: s.Name, Role: role, Feed: fd, Covered: true, Label: fd.Label, FreqKHz: fd.KHz}
	}
	return Decision{Facility: f, Sector: s.Name, Role: role, Covered: true, Label: s.Name}
}

func (x *Index) uncarried(f *Facility, sector, role string) Decision {
	d := Decision{Facility: f, Sector: sector, Role: role, Covered: true, Label: f.Ident + " " + titleCase(role)}
	if fr := f.freqOfKind(role); fr != nil {
		d.FreqKHz = fr.KHz
		if fr.Label != "" {
			d.Label = fr.Label + " " + FormatMHz(fr.KHz)
		} else {
			d.Label += " " + FormatMHz(fr.KHz)
		}
	}
	return d
}

func titleCase(s string) string {
	if s == "" {
		return s
	}
	return string(s[0]-'a'+'A') + s[1:]
}

// Projection limits for the gap ETA.
const (
	projectStep = 30 * time.Second
	projectMax  = 45 * time.Minute
)

// NextCovered dead-reckons the aircraft along its track and returns the first carried feed it
// will reach and the time until then. ok is false when none is reached within projectMax or
// the aircraft is not moving.
func (x *Index) NextCovered(p Position, current string) (Decision, time.Duration, bool) {
	if p.OnGround || !p.HasTrack || p.GsKt < 30 {
		return Decision{}, 0, false
	}
	for t := projectStep; t <= projectMax; t += projectStep {
		h := t.Hours()
		q := p
		q.Lat, q.Lon = Destination(p.Lat, p.Lon, p.TrackDeg, p.GsKt*h)
		if p.HasAlt {
			q.AltFt = max(0, p.AltFt+int(float64(p.VrateFpm)*t.Minutes()))
		}
		if q.Phase == "" || q.Phase == "cruise" || q.Phase == "climb" || q.Phase == "descent" {
			q.Phase = "cruise" // projected legs never trigger the tower rule
		}
		d := x.Controlling(q)
		if d.Feed != nil && d.Key() != current {
			return d, t, true
		}
	}
	return Decision{}, 0, false
}

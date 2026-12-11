// Package homefeed ranks home feed cards (docs/BUSINESS_LOGIC.md §4):
//
//	score = recency * (severity_weight + 0.6*log10(1+views)) * proximity
//	recency = exp(-age_minutes/90); severity high 3, medium 2, low 1
//	proximity = 1.5 pinned/home airport; 1.25 within 150 km of the user; else 1
package homefeed

import (
	"math"
	"sort"
	"time"

	contracts "github.com/squelch/squelch/packages/contracts/go"
)

// Constants of the ranking formula.
const (
	RecencyMinutes   = 90.0
	ViewsWeight      = 0.6
	PinnedBoost      = 1.5
	NearBoost        = 1.25
	NearKm           = 150.0
	earthRadiusKm    = 6371.0
	defaultSeverityW = 1.0
)

// Point is a lat/lon in degrees.
type Point struct{ Lat, Lon float64 }

// Context is what proximity needs about the viewer.
type Context struct {
	Now      time.Time
	Pinned   map[string]bool  // airport ICAO -> pinned (home airport)
	Near     *Point           // the user's position (?near=), optional
	Airports map[string]Point // airport positions for events in the list
}

// SeverityWeight maps severity to its weight.
func SeverityWeight(s *contracts.EventSeverity) float64 {
	if s == nil {
		return defaultSeverityW
	}
	switch *s {
	case contracts.EventSeverityHigh:
		return 3
	case contracts.EventSeverityMedium:
		return 2
	}
	return 1
}

// DistanceKm is the haversine distance.
func DistanceKm(a, b Point) float64 {
	la1, la2 := a.Lat*math.Pi/180, b.Lat*math.Pi/180
	dla, dlo := la2-la1, (b.Lon-a.Lon)*math.Pi/180
	h := math.Sin(dla/2)*math.Sin(dla/2) + math.Cos(la1)*math.Cos(la2)*math.Sin(dlo/2)*math.Sin(dlo/2)
	return 2 * earthRadiusKm * math.Asin(math.Min(1, math.Sqrt(h)))
}

func eventTime(e contracts.Event) time.Time {
	if e.PublishedAt != nil {
		return *e.PublishedAt
	}
	if e.DetectedAt != nil {
		return *e.DetectedAt
	}
	return time.Time{}
}

// Proximity is the proximity factor of an event.
func Proximity(e contracts.Event, c Context) float64 {
	if e.AirportIcao == nil {
		return 1
	}
	if c.Pinned[*e.AirportIcao] {
		return PinnedBoost
	}
	if c.Near != nil {
		if p, ok := c.Airports[*e.AirportIcao]; ok && DistanceKm(*c.Near, p) <= NearKm {
			return NearBoost
		}
	}
	return 1
}

// Score ranks one event card.
func Score(e contracts.Event, c Context) float64 {
	age := c.Now.Sub(eventTime(e)).Minutes()
	if age < 0 {
		age = 0
	}
	views := 0
	if e.ViewCount != nil && *e.ViewCount > 0 {
		views = *e.ViewCount
	}
	return math.Exp(-age/RecencyMinutes) * (SeverityWeight(e.Severity) + ViewsWeight*math.Log10(1+float64(views))) * Proximity(e, c)
}

// Rank orders events by score, best first (stable: ties keep newest first).
func Rank(evs []contracts.Event, c Context) []contracts.Event {
	type scored struct {
		e contracts.Event
		s float64
		t time.Time
	}
	list := make([]scored, len(evs))
	for i, e := range evs {
		list[i] = scored{e, Score(e, c), eventTime(e)}
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].s != list[j].s {
			return list[i].s > list[j].s
		}
		return list[i].t.After(list[j].t)
	})
	out := make([]contracts.Event, len(list))
	for i, x := range list {
		out[i] = x.e
	}
	return out
}

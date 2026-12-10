package ws

import (
	"math"
	"testing"
	"time"
)

func TestValidBbox(t *testing.T) {
	for _, c := range []struct {
		b  []float64
		ok bool
	}{
		{[]float64{-123, 37, -122, 38}, true},
		{[]float64{-180, -90, -175, -85}, true},
		{[]float64{175, 85, 180, 90}, true},
		{[]float64{-123, 37, -118, 42}, true},  // exactly 5 degrees
		{[]float64{-122, 37, -123, 38}, false}, // w >= e
		{[]float64{-123, 38, -122, 37}, false}, // s >= n
		{[]float64{-123, 37, -122, 37}, false}, // s == n
		{[]float64{-123, 37, -117.9, 38}, false},
		{[]float64{-123, 37, -122, 42.1}, false},
		{[]float64{-181, 37, -180, 38}, false},
		{[]float64{179, 37, 181, 38}, false},
		{[]float64{-123, -91, -122, -89}, false},
		{[]float64{-123, 89, -122, 91}, false},
		{[]float64{-123, 37, -122}, false},
		{nil, false},
		{[]float64{math.NaN(), 37, -122, 38}, false},
		{[]float64{-123, 37, math.Inf(1), 38}, false},
	} {
		if got := ValidBbox(c.b); got != c.ok {
			t.Errorf("ValidBbox(%v) = %v, want %v", c.b, got, c.ok)
		}
	}
}

func TestDelayPolicy(t *testing.T) {
	p := Policy{FreeDelay: 60 * time.Second, HomeRadiusNM: 30}
	home := "30000000-0000-7000-8000-000000000001"
	sfo := Viewer{HomeFeedID: &home, HasHome: true, HomeLat: 37.6213, HomeLon: -122.3790}
	nearSFO := [4]float64{-123, 37, -122, 38}         // centre ~9 nm from SFO
	edgeSFO := [4]float64{-122.9, 36.9, -121.9, 37.5} // centre ~25 nm away
	pastSFO := [4]float64{-122.9, 36.7, -121.9, 37.3} // centre ~37 nm away
	jfk := [4]float64{-74.5, 40, -73, 41}

	for name, c := range map[string]struct {
		got, want time.Duration
	}{
		"premium bbox anywhere":   {p.BboxDelay(Viewer{Premium: true}, jfk), 0},
		"free bbox near home":     {p.BboxDelay(sfo, nearSFO), 0},
		"free bbox inside radius": {p.BboxDelay(sfo, edgeSFO), 0},
		"free bbox far from home": {p.BboxDelay(sfo, jfk), 60 * time.Second},
		"free bbox past radius":   {p.BboxDelay(sfo, pastSFO), 60 * time.Second},
		"free bbox without home":  {p.BboxDelay(Viewer{}, nearSFO), 60 * time.Second},
		"premium aircraft":        {p.AircraftDelay(Viewer{Premium: true}), 0},
		"free aircraft near home": {p.AircraftDelay(sfo), 60 * time.Second},
		"free home feed":          {p.FeedDelay(sfo, home), 0},
		"free other feed":         {p.FeedDelay(sfo, "30000000-0000-7000-8000-000000000006"), 60 * time.Second},
		"premium other feed":      {p.FeedDelay(Viewer{Premium: true}, "x"), 0},
	} {
		if c.got != c.want {
			t.Errorf("%s: delay %v, want %v", name, c.got, c.want)
		}
	}
	if d := DistanceNM(37.6213, -122.3790, 40.6413, -73.7781); math.Abs(d-2240) > 20 {
		t.Errorf("SFO-JFK = %.0f nm, want ~2240", d)
	}
}

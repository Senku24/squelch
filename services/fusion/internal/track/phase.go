package track

import "math"

// Phase of flight values (db/schema.sql aircraft_position.phase, contracts positions.fused).
const (
	Ground   = "ground"
	Takeoff  = "takeoff"
	Climb    = "climb"
	Cruise   = "cruise"
	Descent  = "descent"
	Approach = "approach"
	Landing  = "landing"
	Unknown  = "unknown"
)

// Airport is a reference point for height above field and approach geometry.
type Airport struct {
	ICAO        string
	Lat, Lon    float64
	ElevationFt int
}

// Phase thresholds. Tuned on the simulator scenarios and typical airliner profiles.
const (
	taxiMaxKt         = 40   // on the ground and slower: taxiing or parked
	levelFpm          = 300  // |vertical rate| below this is level flight
	takeoffTopAGL     = 1500 // initial climb ends here
	approachTopAGL    = 4000 // descending below this near an airport: approach
	approachRadiusNM  = 15
	landingFlareAGL   = 100 // descending below this near an airport: landing
	nearbyAirportNM   = 30  // beyond this the altitude is treated as height above sea level
	phaseConfirmTicks = 2   // airborne phase changes must hold this many consecutive fixes
)

// phaseInput is everything the classifier needs for one fix.
type phaseInput struct {
	onGround  bool
	gsKt      *float64
	altFt     *float64
	vrateFpm  *float64
	airportNM float64 // distance to the nearest airport (Inf if none known)
	elevFt    float64 // that airport's elevation (0 if none)
	prev      string
}

// classify returns the raw phase for one fix (before hysteresis).
func classify(in phaseInput) string {
	if in.onGround {
		if in.gsKt == nil || *in.gsKt < taxiMaxKt {
			return Ground
		}
		switch in.prev {
		case Approach, Landing, Descent:
			return Landing // rollout
		}
		return Takeoff // takeoff roll
	}
	if in.altFt == nil {
		return Unknown
	}
	agl := *in.altFt
	if in.airportNM <= nearbyAirportNM {
		agl -= in.elevFt
	}
	vr := 0.0
	if in.vrateFpm != nil {
		vr = *in.vrateFpm
	}
	near := in.airportNM <= approachRadiusNM
	switch {
	case agl < takeoffTopAGL && (in.prev == Ground || in.prev == Takeoff) && vr > -levelFpm:
		return Takeoff
	case near && agl < landingFlareAGL && (in.prev == Approach || in.prev == Landing || vr <= -levelFpm):
		return Landing
	case vr >= levelFpm:
		return Climb
	case vr <= -levelFpm:
		if near && agl < approachTopAGL {
			return Approach
		}
		return Descent
	}
	// Level flight.
	if near && agl < approachTopAGL && (in.prev == Approach || in.prev == Landing) {
		return Approach // level segment on the approach (e.g. intercepting the glideslope)
	}
	// Any other level flight, including a low level-off between climb segments, is cruise.
	return Cruise
}

// phaseState applies hysteresis: ground transitions are immediate (on_ground is a discrete,
// reliable bit); airborne changes need phaseConfirmTicks consecutive agreeing fixes so a single
// noisy vertical rate does not flip the label.
type phaseState struct {
	cur       string
	candidate string
	count     int
}

func (s *phaseState) next(raw string, groundChanged bool) string {
	switch {
	case s.cur == "" || s.cur == Unknown || groundChanged || raw == Ground:
		s.cur, s.candidate, s.count = raw, "", 0
	case raw == s.cur:
		s.candidate, s.count = "", 0
	case raw == s.candidate:
		s.count++
		if s.count >= phaseConfirmTicks {
			s.cur, s.candidate, s.count = raw, "", 0
		}
	default:
		s.candidate, s.count = raw, 1
		if phaseConfirmTicks <= 1 {
			s.cur, s.candidate, s.count = raw, "", 0
		}
	}
	return s.cur
}

// haversineNM is the great-circle distance in nautical miles.
func haversineNM(lat1, lon1, lat2, lon2 float64) float64 {
	const r = math.Pi / 180
	dLat, dLon := (lat2-lat1)*r, (lon2-lon1)*r
	a := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(lat1*r)*math.Cos(lat2*r)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earthRadiusM * math.Asin(math.Min(1, math.Sqrt(a))) * mToNM
}

// nearest returns the closest airport and its distance (Inf when the list is empty).
func nearest(airports []Airport, lat, lon float64) (Airport, float64) {
	best, bestD := Airport{}, math.Inf(1)
	for _, a := range airports {
		if math.Abs(a.Lat-lat) > 2 || math.Abs(a.Lon-lon) > 3 {
			continue // cheap prefilter: farther than ~120 nm
		}
		if d := haversineNM(lat, lon, a.Lat, a.Lon); d < bestD {
			best, bestD = a, d
		}
	}
	return best, bestD
}

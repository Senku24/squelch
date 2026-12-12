package ws

import (
	"math"
	"time"
)

// Error codes (contracts/websocket.md "Positions delivery").
const (
	CodeInvalidMessage       = "invalid_message"
	CodeInvalidBbox          = "invalid_bbox"
	CodeTooManySubscriptions = "too_many_subscriptions"
	CodeUnknownSubscription  = "unknown_subscription"
	CodeUnsupportedChannel   = "unsupported_channel"
	CodeUnauthorized         = "unauthorized"
)

// Per-connection subscription limits.
var subLimits = map[string]int{"feed": 3, "bbox": 1, "aircraft": 1}

// MaxBboxSpanDeg is the largest bbox side in degrees.
const MaxBboxSpanDeg = 5.0

// ValidBbox checks [w,s,e,n]: w < e, s < n, |lat| <= 90, |lon| <= 180, each side <= 5 degrees.
func ValidBbox(b []float64) bool {
	if len(b) != 4 {
		return false
	}
	for _, v := range b {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	w, s, e, n := b[0], b[1], b[2], b[3]
	return w < e && s < n &&
		w >= -180 && e <= 180 && s >= -90 && n <= 90 &&
		e-w <= MaxBboxSpanDeg && n-s <= MaxBboxSpanDeg
}

// InBbox reports whether (lat, lon) lies inside [w,s,e,n] (edges included).
func InBbox(b [4]float64, lat, lon float64) bool {
	return lon >= b[0] && lon <= b[2] && lat >= b[1] && lat <= b[3]
}

const earthRadiusNM = 3440.065

// DistanceNM is the great-circle distance in nautical miles.
func DistanceNM(lat1, lon1, lat2, lon2 float64) float64 {
	rad := math.Pi / 180
	dLat, dLon := (lat2-lat1)*rad, (lon2-lon1)*rad
	a := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earthRadiusNM * math.Asin(math.Min(1, math.Sqrt(a)))
}

// Viewer is what the delay policy needs about the caller, re-read from the database at each
// subscribe (never trusted from the token).
type Viewer struct {
	Premium          bool
	HomeFeedID       *string
	HasHome          bool
	HomeLat, HomeLon float64
}

// Policy computes delays (docs/BUSINESS_LOGIC.md §5: positions are delayed when listening is).
type Policy struct {
	FreeDelay    time.Duration // 60 s; must match the d60 audio rendition
	HomeRadiusNM float64       // 30 nm around the home feed's airport
}

// BboxDelay: premium 0; free 0 when the bbox centre is within HomeRadiusNM of the home
// airport (the user listens to that airport in real time), FreeDelay otherwise.
func (p Policy) BboxDelay(v Viewer, b [4]float64) time.Duration {
	if v.Premium {
		return 0
	}
	if v.HasHome && DistanceNM((b[1]+b[3])/2, (b[0]+b[2])/2, v.HomeLat, v.HomeLon) <= p.HomeRadiusNM {
		return 0
	}
	return p.FreeDelay
}

// AircraftDelay: premium 0; free always FreeDelay. The aircraft channel follows one flight
// wherever it goes (Follow is mostly away from home), so a subscribe-time "near home" check
// would keep streaming that flight in real time after it leaves the home area. Free users
// near home still see real-time dots through their bbox subscription.
func (p Policy) AircraftDelay(v Viewer) time.Duration {
	if v.Premium {
		return 0
	}
	return p.FreeDelay
}

// FeedDelay mirrors the audio rendition: premium or the home feed listen in real time.
func (p Policy) FeedDelay(v Viewer, feedID string) time.Duration {
	if v.Premium || (v.HomeFeedID != nil && *v.HomeFeedID == feedID) {
		return 0
	}
	return p.FreeDelay
}

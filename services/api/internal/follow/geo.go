// Package follow implements Follow and AutoSwitch (docs/BUSINESS_LOGIC.md §2): which carried
// feed controls a followed aircraft, from facility geometry and the latest fused position,
// overridden by handoffs heard on the radio, with hysteresis, a never-mid-transmission rule,
// and the coverage-gap state.
package follow

import "math"

const earthRadiusNM = 3440.065

// LonLat is a GeoJSON position.
type LonLat [2]float64

// DistanceNM is the great-circle distance in nautical miles.
func DistanceNM(lat1, lon1, lat2, lon2 float64) float64 {
	rad := math.Pi / 180
	dLat, dLon := (lat2-lat1)*rad, (lon2-lon1)*rad
	a := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earthRadiusNM * math.Asin(math.Min(1, math.Sqrt(a)))
}

// Destination moves distNM along trackDeg from (lat, lon).
func Destination(lat, lon, trackDeg, distNM float64) (float64, float64) {
	rad := math.Pi / 180
	d := distNM / earthRadiusNM
	brg := trackDeg * rad
	la1, lo1 := lat*rad, lon*rad
	la2 := math.Asin(math.Sin(la1)*math.Cos(d) + math.Cos(la1)*math.Sin(d)*math.Cos(brg))
	lo2 := lo1 + math.Atan2(math.Sin(brg)*math.Sin(d)*math.Cos(la1), math.Cos(d)-math.Sin(la1)*math.Sin(la2))
	lon2 := math.Mod(lo2/rad+540, 360) - 180
	return la2 / rad, lon2
}

// InRing reports whether (lat, lon) lies inside the polygon ring (ray casting; the closing
// vertex may or may not be repeated).
func InRing(ring []LonLat, lat, lon float64) bool {
	n := len(ring)
	if n < 3 {
		return false
	}
	in := false
	for i, j := 0, n-1; i < n; j, i = i, i+1 {
		xi, yi := ring[i][0], ring[i][1]
		xj, yj := ring[j][0], ring[j][1]
		if (yi > lat) != (yj > lat) && lon < (xj-xi)*(lat-yi)/(yj-yi)+xi {
			in = !in
		}
	}
	return in
}

// ringArea is a rough planar area used to prefer the most specific (smallest) sector.
func ringArea(ring []LonLat) float64 {
	var a float64
	for i, j := 0, len(ring)-1; i < len(ring); j, i = i, i+1 {
		a += (ring[j][0] + ring[i][0]) * (ring[j][1] - ring[i][1])
	}
	return math.Abs(a / 2)
}

package track

import "math"

// Constant-velocity Kalman filters. The horizontal filter runs in a local east/north tangent
// plane in metres around an origin near the aircraft; the vertical filter runs in feet. Both use
// white-acceleration process noise and sequential scalar measurement updates (equivalent to a
// joint update because the measurement noise is diagonal).

const (
	earthRadiusM = 6371008.8
	ktToMS       = 0.514444
	mToNM        = 1 / 1852.0
)

// Noise parameters. ADS-B positions with NACp >= 8 are good to ~30 m; ground speed and track
// come from the aircraft's own velocity report.
const (
	horizAccel = 2.0  // m/s^2 process noise (airliners rarely exceed this horizontally)
	posSigma   = 30.0 // m
	velSigma   = 2.0  // m/s
	vertAccel  = 8.0  // ft/s^2
	altSigma   = 25.0 // ft (barometric altitude is reported in 25 ft steps)
	vrateSigma = 2.5  // ft/s (~150 fpm)
	// gateM is the largest position innovation accepted; beyond it the fix is an outlier.
	gateM = 3000.0
)

type cv2 struct {
	lat0, lon0, cos0 float64
	x                [4]float64 // e, n, ve, vn
	p                [4][4]float64
}

func newCV2(lat, lon float64) *cv2 {
	k := &cv2{lat0: lat, lon0: lon, cos0: math.Cos(lat * math.Pi / 180)}
	k.p[0][0], k.p[1][1] = posSigma*posSigma, posSigma*posSigma
	k.p[2][2], k.p[3][3] = 150*150, 150*150 // unknown velocity: +-150 m/s
	return k
}

func (k *cv2) toENU(lat, lon float64) (e, n float64) {
	return (lon - k.lon0) * math.Pi / 180 * earthRadiusM * k.cos0, (lat - k.lat0) * math.Pi / 180 * earthRadiusM
}

func (k *cv2) toLatLon(e, n float64) (lat, lon float64) {
	return k.lat0 + n/earthRadiusM*180/math.Pi, k.lon0 + e/(earthRadiusM*k.cos0)*180/math.Pi
}

// rebase moves the tangent-plane origin to the current estimate once the aircraft is far from
// it, so the flat-earth approximation stays accurate.
func (k *cv2) rebase() {
	if math.Abs(k.x[0]) < 100_000 && math.Abs(k.x[1]) < 100_000 {
		return
	}
	lat, lon := k.toLatLon(k.x[0], k.x[1])
	k.lat0, k.lon0, k.cos0 = lat, lon, math.Cos(lat*math.Pi/180)
	k.x[0], k.x[1] = 0, 0
}

func (k *cv2) predict(dt float64) {
	if dt <= 0 {
		return
	}
	k.x[0] += k.x[2] * dt
	k.x[1] += k.x[3] * dt
	// P = F P F^T + Q with F = [[I, dt*I], [0, I]].
	var f [4][4]float64
	for i := range 4 {
		f[i][i] = 1
	}
	f[0][2], f[1][3] = dt, dt
	var fp, out [4][4]float64
	for i := range 4 {
		for j := range 4 {
			for m := range 4 {
				fp[i][j] += f[i][m] * k.p[m][j]
			}
		}
	}
	for i := range 4 {
		for j := range 4 {
			for m := range 4 {
				out[i][j] += fp[i][m] * f[j][m]
			}
		}
	}
	q := horizAccel * horizAccel
	dt2, dt3 := dt*dt, dt*dt*dt
	for _, ax := range [2][2]int{{0, 2}, {1, 3}} {
		i, v := ax[0], ax[1]
		out[i][i] += q * dt3 / 3
		out[i][v] += q * dt2 / 2
		out[v][i] += q * dt2 / 2
		out[v][v] += q * dt
	}
	k.p = out
}

// update applies one scalar measurement of state component i with variance r. It returns the
// innovation.
func (k *cv2) update(i int, z, r float64) float64 {
	y := z - k.x[i]
	s := k.p[i][i] + r
	var g [4]float64
	for m := range 4 {
		g[m] = k.p[m][i] / s
	}
	for m := range 4 {
		k.x[m] += g[m] * y
	}
	var row [4]float64
	copy(row[:], k.p[i][:])
	for a := range 4 {
		for b := range 4 {
			k.p[a][b] -= g[a] * row[b]
		}
	}
	return y
}

// innovation is the distance from the predicted position to a fix, in metres.
func (k *cv2) innovation(lat, lon float64) float64 {
	e, n := k.toENU(lat, lon)
	return math.Hypot(e-k.x[0], n-k.x[1])
}

func (k *cv2) measure(lat, lon float64, gsKt, trackDeg *float64) {
	e, n := k.toENU(lat, lon)
	k.update(0, e, posSigma*posSigma)
	k.update(1, n, posSigma*posSigma)
	if gsKt != nil && trackDeg != nil {
		v := *gsKt * ktToMS
		rad := *trackDeg * math.Pi / 180
		k.update(2, v*math.Sin(rad), velSigma*velSigma)
		k.update(3, v*math.Cos(rad), velSigma*velSigma)
	}
	k.rebase()
}

// stateAt returns position and velocity extrapolated by dt seconds (dt may be negative)
// without changing the filter.
func (k *cv2) stateAt(dt float64) (lat, lon, gsKt, trackDeg float64) {
	lat, lon = k.toLatLon(k.x[0]+k.x[2]*dt, k.x[1]+k.x[3]*dt)
	gsKt = math.Hypot(k.x[2], k.x[3]) / ktToMS
	trackDeg = math.Mod(math.Atan2(k.x[2], k.x[3])*180/math.Pi+360, 360)
	return
}

type cv1 struct {
	x [2]float64 // ft, ft/s
	p [2][2]float64
}

func newCV1(alt float64) *cv1 {
	k := &cv1{x: [2]float64{alt, 0}}
	k.p[0][0], k.p[1][1] = altSigma*altSigma, 50*50
	return k
}

func (k *cv1) predict(dt float64) {
	if dt <= 0 {
		return
	}
	k.x[0] += k.x[1] * dt
	p00, p01, p11 := k.p[0][0], k.p[0][1], k.p[1][1]
	q := vertAccel * vertAccel
	k.p[0][0] = p00 + 2*dt*p01 + dt*dt*p11 + q*dt*dt*dt/3
	k.p[0][1] = p01 + dt*p11 + q*dt*dt/2
	k.p[1][0] = k.p[0][1]
	k.p[1][1] = p11 + q*dt
}

func (k *cv1) update(i int, z, r float64) {
	y := z - k.x[i]
	s := k.p[i][i] + r
	g0, g1 := k.p[0][i]/s, k.p[1][i]/s
	k.x[0] += g0 * y
	k.x[1] += g1 * y
	r0, r1 := k.p[i][0], k.p[i][1]
	k.p[0][0] -= g0 * r0
	k.p[0][1] -= g0 * r1
	k.p[1][0] -= g1 * r0
	k.p[1][1] -= g1 * r1
}

func (k *cv1) measure(alt float64, vrateFpm *int) {
	k.update(0, alt, altSigma*altSigma)
	if vrateFpm != nil {
		k.update(1, float64(*vrateFpm)/60, vrateSigma*vrateSigma)
	}
}

package httpapi

import (
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/api/internal/auth"
	"github.com/squelch/squelch/services/api/internal/problem"
	"github.com/squelch/squelch/services/api/internal/store"
	"github.com/squelch/squelch/services/api/internal/telemetry"
)

// Replay alignment (WP9 acceptance: transcript and positions within 250 ms).
//
// Positions are fused on the whole-second UTC grid (aircraft_position.ts, 1 Hz, ADS-B/GPS
// time). Transmission start_ts is stored already corrected by the receiver's measured clock
// offset (transmission.clock_offset_ms, contracts/edge-protocol.md; ingest warns above
// 500 ms skew), and word times are offsets from start_ts. Clients place the map at
// start_ts + t0_ms by interpolating linearly between the two bracketing 1 Hz points, so the
// residual error is the corrected clock residual (tens of ms) plus interpolation error, well
// under 250 ms at airport speeds. Both sides come from the same window [from, to), so a scrub
// never mixes windows.

const (
	// RawPositionsRetention is how long 1 Hz positions are kept before only the 1-minute
	// downsample remains (TimescaleDB retention policy on aircraft_position).
	RawPositionsRetention = 30 * 24 * time.Hour
	maxBBoxDegrees        = 2.0 // about 120 nm: replay is around one airport or approach area
)

// parseBBox parses "minLon,minLat,maxLon,maxLat".
func parseBBox(s string) (store.BBox, bool) {
	parts := strings.Split(s, ",")
	if len(parts) != 4 {
		return store.BBox{}, false
	}
	var v [4]float64
	for i, p := range parts {
		f, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return store.BBox{}, false
		}
		v[i] = f
	}
	b := store.BBox{MinLon: v[0], MinLat: v[1], MaxLon: v[2], MaxLat: v[3]}
	ok := b.MinLon >= -180 && b.MaxLon <= 180 && b.MinLat >= -90 && b.MaxLat <= 90 &&
		b.MinLon < b.MaxLon && b.MinLat < b.MaxLat // no antimeridian crossing
	return b, ok
}

// GetPositions returns historical positions for replay, grouped by aircraft, 1 Hz. Tier
// windows are those of history (free and monthly/flight pass: 24 h; annual: 30 days; 402
// tier_window beyond). Free users never see positions newer than the 60 s delay. It does not
// count against the free replay quota: the history request of the same replay does.
func (s *Server) GetPositions(w http.ResponseWriter, r *http.Request, params contracts.GetPositionsParams) {
	b, ok := parseBBox(params.Bbox)
	if !ok {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "bbox must be minLon,minLat,maxLon,maxLat")
		return
	}
	if b.MaxLon-b.MinLon > maxBBoxDegrees || b.MaxLat-b.MinLat > maxBBoxDegrees {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "bbox may span at most 2 degrees each way")
		return
	}
	from, to := params.From, params.To
	if !to.After(from) || to.Sub(from) > MaxHistorySpan {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "to must be after from, at most 60 minutes later")
		return
	}
	ctx := r.Context()
	now := s.d.Now()
	tier, err := s.d.Store.TierFor(ctx, auth.FromContext(ctx).UserID())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if from.Before(now.Add(-ReplayWindow(tier))) {
		telemetry.PositionsReplayed.WithLabelValues("tier_window").Inc()
		problem.New(http.StatusPaymentRequired, problem.TierWindow, "this replay is older than your plan keeps").WithUpgrade(WindowUpgrade(tier)).Write(w)
		return
	}
	if !tier.Premium {
		if lim := now.Add(-FreeDelaySeconds * time.Second); to.After(lim) {
			to = lim
		}
	}
	type track struct {
		Icao24   string               `json:"icao24"`
		Callsign string               `json:"callsign,omitempty"`
		Points   []contracts.Position `json:"points"`
	}
	out := []track{}
	if to.After(from) {
		tracks, truncated, err := s.d.Store.Positions(ctx, b, from.UTC(), to.UTC(), now.Add(-RawPositionsRetention), s.d.Clips.PositionsMaxPoints)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		result := "ok"
		if truncated {
			result = "truncated"
			w.Header().Set("X-Squelch-Truncated", "true") // narrow the bbox or window
		}
		telemetry.PositionsReplayed.WithLabelValues(result).Inc()
		for _, t := range tracks {
			tr := track{Icao24: t.Icao24, Callsign: t.Callsign, Points: make([]contracts.Position, 0, len(t.Points))}
			for _, p := range t.Points {
				lat, lon := float32(p.Lat), float32(p.Lon)
				tr.Points = append(tr.Points, contracts.Position{T: ptr(p.Ts.UTC()), Lat: &lat, Lon: &lon, AltFt: p.AltFt,
					GsKt: p.GsKt, TrackDeg: p.TrackDeg, OnGround: ptr(p.OnGround)})
			}
			out = append(out, tr)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"aircraft": out})
}

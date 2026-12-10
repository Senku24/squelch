// Package adsblol polls the adsb.lol REST API (ODbL; attribute "Aircraft data © adsb.lol
// contributors, ODbL") for configured areas, within the key's daily request budget and behind a
// circuit breaker, and hands the fixes to fusion as positions.raw with source "adsblol".
//
// adsb.lol is the only third-party ADS-B source allowed in production (CLAUDE.md).
package adsblol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/squelch/squelch/services/fusion/internal/metrics"
	"github.com/squelch/squelch/services/fusion/internal/track"
)

// Area is a polled circle (adsb.lol serves point + radius, max 250 nm).
type Area struct {
	Name     string
	Lat, Lon float64
	RadiusNM float64
}

// Client calls the adsb.lol v2 API.
type Client struct {
	Base string // e.g. https://api.adsb.lol
	Key  string // sent as x-api-key
	HTTP *http.Client
}

// HTTPError is a non-200 response.
type HTTPError struct {
	Status     int
	RetryAfter time.Duration
}

func (e *HTTPError) Error() string { return fmt.Sprintf("adsb.lol: HTTP %d", e.Status) }

// readsb dbFlags bits.
const (
	flagPIA  = 4 // privacy ICAO address
	flagLADD = 8 // FAA Limiting Aircraft Data Displayed
)

const maxSeenPos = 30 // seconds; older positions are stale

type acJSON struct {
	Hex      string          `json:"hex"`
	Flight   *string         `json:"flight"`
	Reg      *string         `json:"r"`
	Type     *string         `json:"t"`
	Category *string         `json:"category"`
	Lat      *float64        `json:"lat"`
	Lon      *float64        `json:"lon"`
	AltBaro  json.RawMessage `json:"alt_baro"` // number or "ground"
	GS       *float64        `json:"gs"`
	Track    *float64        `json:"track"`
	BaroRate *float64        `json:"baro_rate"`
	GeomRate *float64        `json:"geom_rate"`
	Squawk   *string         `json:"squawk"`
	SeenPos  *float64        `json:"seen_pos"`
	DBFlags  int             `json:"dbFlags"`
}

type respJSON struct {
	Now float64  `json:"now"`
	AC  []acJSON `json:"ac"`
}

// Fetch returns the fixes in one area, already filtered: no non-ICAO (TIS-B "~") addresses, no
// LADD or PIA flagged aircraft, no stale or position-less entries. Per-entry outcomes are
// counted in adsblol_positions_total.
func (c *Client) Fetch(ctx context.Context, a Area) ([]track.Obs, error) {
	u := fmt.Sprintf("%s/v2/lat/%s/lon/%s/dist/%s", strings.TrimRight(c.Base, "/"),
		strconv.FormatFloat(a.Lat, 'f', 4, 64), strconv.FormatFloat(a.Lon, 'f', 4, 64),
		strconv.FormatFloat(a.RadiusNM, 'f', 0, 64))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "squelch-fusion/1")
	if c.Key != "" {
		req.Header.Set("x-api-key", c.Key)
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		he := &HTTPError{Status: resp.StatusCode}
		if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
			he.RetryAfter = time.Duration(s) * time.Second
		}
		return nil, he
	}
	var body respJSON
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&body); err != nil {
		return nil, fmt.Errorf("adsb.lol: decode: %w", err)
	}
	now := time.Now()
	switch {
	case body.Now > 1e12:
		now = time.UnixMilli(int64(body.Now))
	case body.Now > 0:
		now = time.UnixMilli(int64(body.Now * 1000))
	}
	return Parse(body.AC, now), nil
}

// Parse converts response entries to fixes.
func Parse(acs []acJSON, now time.Time) []track.Obs {
	out := make([]track.Obs, 0, len(acs))
	for _, ac := range acs {
		hex := strings.ToLower(strings.TrimSpace(ac.Hex))
		switch {
		case len(hex) != 6 || strings.HasPrefix(hex, "~") || !isHex(hex):
			metrics.ADSBLolPositions.WithLabelValues("invalid").Inc()
			continue
		case ac.DBFlags&(flagLADD|flagPIA) != 0:
			metrics.ADSBLolPositions.WithLabelValues("ladd_flag").Inc()
			continue
		case ac.Lat == nil || ac.Lon == nil || ac.SeenPos == nil:
			metrics.ADSBLolPositions.WithLabelValues("invalid").Inc()
			continue
		case *ac.SeenPos > maxSeenPos:
			metrics.ADSBLolPositions.WithLabelValues("stale").Inc()
			continue
		}
		o := track.Obs{
			Icao24: hex, Ts: now.Add(-time.Duration(*ac.SeenPos * float64(time.Second))).UTC(),
			Lat: *ac.Lat, Lon: *ac.Lon, GsKt: ac.GS, TrackDeg: ac.Track, Source: track.SourceADSBLol,
			Callsign: trimmed(ac.Flight), Squawk: trimmed(ac.Squawk), Registration: trimmed(ac.Reg),
			TypeCode: trimmed(ac.Type), Category: trimmed(ac.Category),
		}
		var alt any
		if len(ac.AltBaro) > 0 && json.Unmarshal(ac.AltBaro, &alt) == nil {
			switch v := alt.(type) {
			case string:
				o.OnGround = v == "ground"
			case float64:
				a := int(v)
				o.AltFt = &a
			}
		}
		if r := ac.BaroRate; r != nil {
			v := int(*r)
			o.VrateFpm = &v
		} else if r := ac.GeomRate; r != nil {
			v := int(*r)
			o.VrateFpm = &v
		}
		out = append(out, o)
	}
	return out
}

func isHex(s string) bool {
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func trimmed(s *string) *string {
	if s == nil {
		return nil
	}
	t := strings.TrimSpace(*s)
	if t == "" {
		return nil
	}
	return &t
}

// Poller polls the areas round robin, one request per Interval, while its context lives.
type Poller struct {
	Client   *Client
	Areas    []Area
	Interval time.Duration
	Breaker  *Breaker
	// Blocked reports a block-listed aircraft (icao24 or registration); those never leave here.
	Blocked func(icao string, registration *string) bool
	// Publish forwards accepted fixes (to positions.raw).
	Publish func(ctx context.Context, obs []track.Obs) error
	Log     *slog.Logger
	Now     func() time.Time
}

// Run polls until ctx ends.
func (p *Poller) Run(ctx context.Context) {
	if len(p.Areas) == 0 {
		return
	}
	if p.Now == nil {
		p.Now = time.Now
	}
	t := time.NewTicker(p.Interval)
	defer t.Stop()
	for i := 0; ; i++ {
		p.PollOnce(ctx, p.Areas[i%len(p.Areas)])
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// PollOnce makes at most one request (none while the breaker is open) and reports the outcome.
func (p *Poller) PollOnce(ctx context.Context, a Area) {
	now := p.Now()
	defer func() { metrics.ADSBLolBreaker.Set(float64(p.Breaker.State(p.Now()))) }()
	if !p.Breaker.Allow(now) {
		metrics.ADSBLolRequests.WithLabelValues("skipped_open").Inc()
		return
	}
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	obs, err := p.Client.Fetch(rctx, a)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		var he *HTTPError
		switch {
		case errors.As(err, &he) && he.Status == http.StatusTooManyRequests:
			// Over the daily quota: not an outage, but nothing will succeed until Retry-After.
			metrics.ADSBLolRequests.WithLabelValues("http_429").Inc()
			p.Breaker.Trip(now, min(max(he.RetryAfter, time.Minute), 6*time.Hour))
		case errors.As(err, &he) && he.Status >= 500:
			metrics.ADSBLolRequests.WithLabelValues("http_5xx").Inc()
			p.Breaker.Failure(now)
		case errors.As(err, &he):
			metrics.ADSBLolRequests.WithLabelValues("http_4xx").Inc()
			p.Breaker.Failure(now) // e.g. a revoked key: back off instead of hammering
		default:
			metrics.ADSBLolRequests.WithLabelValues("error").Inc()
			p.Breaker.Failure(now)
		}
		p.Log.Warn("adsb.lol request failed; own-receiver coverage continues", "area", a.Name, "err", err,
			"breaker", p.Breaker.State(p.Now()).String())
		return
	}
	p.Breaker.Success()
	metrics.ADSBLolRequests.WithLabelValues("ok").Inc()
	kept := obs[:0]
	for _, o := range obs {
		if p.Blocked != nil && p.Blocked(o.Icao24, o.Registration) {
			metrics.ADSBLolPositions.WithLabelValues("blocked").Inc()
			continue
		}
		kept = append(kept, o)
	}
	if len(kept) == 0 {
		return
	}
	if err := p.Publish(ctx, kept); err != nil {
		p.Log.Warn("adsb.lol fixes not published", "area", a.Name, "n", len(kept), "err", err)
		return
	}
	metrics.ADSBLolPositions.WithLabelValues("published").Add(float64(len(kept)))
}

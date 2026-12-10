// Package adsb reads decoded aircraft from the local readsb (or dump1090-fa) aircraft.json and
// turns new positions into edge-protocol messages. The decoder does the Mode S/Beast decoding;
// the edge forwards every aircraft unfiltered (privacy filters such as FAA LADD run in cloud
// fusion before anything is stored).
package adsb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/squelch/squelch/packages/edgekit/proto"
	"github.com/squelch/squelch/services/edge/internal/config"
)

// maxPositionAgeS drops positions the decoder has not refreshed recently.
const maxPositionAgeS = 10

type aircraftJSON struct {
	Now      float64    `json:"now"`
	Aircraft []aircraft `json:"aircraft"`
}

type aircraft struct {
	Hex      string          `json:"hex"`
	Flight   string          `json:"flight"`
	AltBaro  json.RawMessage `json:"alt_baro"` // number or "ground"
	Altitude json.RawMessage `json:"altitude"` // older dump1090
	GS       *float64        `json:"gs"`
	Speed    *float64        `json:"speed"`
	Track    *float64        `json:"track"`
	BaroRate *float64        `json:"baro_rate"`
	GeomRate *float64        `json:"geom_rate"`
	VertRate *float64        `json:"vert_rate"`
	Squawk   string          `json:"squawk"`
	Lat      *float64        `json:"lat"`
	Lon      *float64        `json:"lon"`
	SeenPos  *float64        `json:"seen_pos"`
}

// Parse converts an aircraft.json document to messages with a position.
func Parse(data []byte) ([]proto.ADSBMessage, error) {
	var doc aircraftJSON
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("adsb: %w", err)
	}
	if doc.Now == 0 {
		return nil, errors.New("adsb: aircraft.json has no \"now\"")
	}
	var out []proto.ADSBMessage
	for _, a := range doc.Aircraft {
		hex := strings.ToLower(strings.TrimSpace(a.Hex))
		if len(hex) != 6 || strings.HasPrefix(hex, "~") || a.Lat == nil || a.Lon == nil || a.SeenPos == nil || *a.SeenPos > maxPositionAgeS {
			continue // non-ICAO (TIS-B) address, or no fresh position
		}
		m := proto.ADSBMessage{Icao24: hex, TsMs: int64(math.Round((doc.Now - *a.SeenPos) * 1000)), Lat: *a.Lat, Lon: *a.Lon}
		alt := a.AltBaro
		if len(alt) == 0 {
			alt = a.Altitude
		}
		if string(alt) == `"ground"` {
			m.OnGround = true
		} else if len(alt) > 0 {
			var ft float64
			if json.Unmarshal(alt, &ft) == nil {
				v := int(math.Round(ft))
				m.AltFt = &v
			}
		}
		m.GsKt = first(a.GS, a.Speed)
		m.TrackDeg = a.Track
		if r := first(a.BaroRate, a.GeomRate, a.VertRate); r != nil {
			v := int(math.Round(*r))
			m.VrateFpm = &v
		}
		if sq := strings.TrimSpace(a.Squawk); sq != "" {
			m.Squawk = &sq
		}
		if cs := strings.TrimSpace(a.Flight); cs != "" {
			m.Callsign = &cs
		}
		out = append(out, m)
	}
	return out, nil
}

func first(vs ...*float64) *float64 {
	for _, v := range vs {
		if v != nil {
			return v
		}
	}
	return nil
}

// Poller reads aircraft.json and returns only positions newer than the last one sent per aircraft.
type Poller struct {
	cfg    config.ADSB
	client *http.Client
	last   map[string]int64
	seen   map[string]time.Time
}

// NewPoller creates a poller.
func NewPoller(cfg config.ADSB) *Poller {
	return &Poller{cfg: cfg, client: &http.Client{Timeout: 3 * time.Second}, last: map[string]int64{}, seen: map[string]time.Time{}}
}

func (p *Poller) read(ctx context.Context) ([]byte, error) {
	if p.cfg.File != "" {
		return os.ReadFile(p.cfg.File)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.cfg.URL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("adsb: %s: HTTP %d", p.cfg.URL, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 32<<20))
}

// Poll returns new positions.
func (p *Poller) Poll(ctx context.Context) ([]proto.ADSBMessage, error) {
	data, err := p.read(ctx)
	if err != nil {
		return nil, err
	}
	msgs, err := Parse(data)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	out := msgs[:0]
	for _, m := range msgs {
		p.seen[m.Icao24] = now
		if m.TsMs <= p.last[m.Icao24] {
			continue
		}
		p.last[m.Icao24] = m.TsMs
		out = append(out, m)
	}
	for id, t := range p.seen {
		if now.Sub(t) > 5*time.Minute {
			delete(p.seen, id)
			delete(p.last, id)
		}
	}
	return out, nil
}

// Run polls every cfg.PollMs and hands new messages to out until ctx ends.
func Run(ctx context.Context, cfg config.ADSB, log *slog.Logger, out func([]proto.ADSBMessage)) {
	p := NewPoller(cfg)
	t := time.NewTicker(time.Duration(cfg.PollMs) * time.Millisecond)
	defer t.Stop()
	failing := false
	for {
		msgs, err := p.Poll(ctx)
		switch {
		case err != nil && !failing:
			log.Warn("adsb: decoder unavailable", "err", err)
			failing = true
		case err == nil:
			if failing {
				log.Info("adsb: decoder back")
			}
			failing = false
			if len(msgs) > 0 {
				out(msgs)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

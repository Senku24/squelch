package httpapi

import (
	"context"
	"sync"
	"time"

	"github.com/squelch/squelch/services/api/internal/callsign"
)

// ClipConfig tunes POST /v1/clips (WP9).
type ClipConfig struct {
	ShareBaseURL       string        // public share page base; share_url = ShareBaseURL + "/c/" + slug
	URLTTL             time.Duration // presigned clip audio/video URL lifetime
	TTLFree            time.Duration // clip lifetime, free creator
	TTLPremium         time.Duration // clip lifetime, premium creator
	DailyLimitFree     int           // clips per user per UTC day
	DailyLimitPremium  int
	IdempotencyTTL     time.Duration // Redis Idempotency-Key retention (docs/BACKEND.md §6: 24 h)
	PositionsMaxPoints int           // GET /v1/positions cap on points per response
}

// LessonConfig tunes the Learn ATC endpoints (WP12).
type LessonConfig struct {
	AudioPrefix string        // S3 prefix of the lesson TTS build: {prefix}{lesson_id}/manifest.json
	URLTTL      time.Duration // presigned line audio URL lifetime
	ManifestTTL time.Duration // in-memory manifest cache
}

func (c *ClipConfig) defaults() {
	if c.ShareBaseURL == "" {
		c.ShareBaseURL = "http://localhost:3000"
	}
	if c.URLTTL <= 0 {
		c.URLTTL = time.Hour
	}
	if c.TTLFree <= 0 {
		c.TTLFree = 30 * 24 * time.Hour
	}
	if c.TTLPremium <= 0 {
		c.TTLPremium = 90 * 24 * time.Hour
	}
	if c.DailyLimitFree <= 0 {
		c.DailyLimitFree = 5
	}
	if c.DailyLimitPremium <= 0 {
		c.DailyLimitPremium = 50
	}
	if c.IdempotencyTTL <= 0 {
		c.IdempotencyTTL = 24 * time.Hour
	}
	if c.PositionsMaxPoints <= 0 {
		c.PositionsMaxPoints = 250_000
	}
}

func (c *LessonConfig) defaults() {
	if c.AudioPrefix == "" {
		c.AudioPrefix = "lessons/"
	}
	if c.URLTTL <= 0 {
		c.URLTTL = time.Hour
	}
	if c.ManifestTTL <= 0 {
		c.ManifestTTL = 5 * time.Minute
	}
}

// extras holds per-server caches for the WP9/WP12 handlers.
type extras struct {
	airlinesMu sync.Mutex
	airlines   *callsign.Directory
	airlinesAt time.Time

	manifestsMu sync.Mutex
	manifests   map[string]cachedManifest
}

func newExtras(d *Deps) *extras {
	d.Clips.defaults()
	d.Lessons.defaults()
	return &extras{manifests: map[string]cachedManifest{}}
}

const airlineCacheTTL = 10 * time.Minute

// directory returns the airline telephony directory, reloading it every 10 minutes. On a
// database error the previous directory (or nil: ICAO-shaped callsigns only) is used.
func (s *Server) directory(ctx context.Context) *callsign.Directory {
	x := s.x
	x.airlinesMu.Lock()
	defer x.airlinesMu.Unlock()
	if x.airlines != nil && time.Since(x.airlinesAt) < airlineCacheTTL {
		return x.airlines
	}
	list, err := s.d.Store.Airlines(ctx)
	if err != nil {
		s.d.Log.Warn("airline directory not loaded", "component", "search", "err", err)
		return x.airlines
	}
	x.airlines, x.airlinesAt = callsign.NewDirectory(list), time.Now()
	return x.airlines
}

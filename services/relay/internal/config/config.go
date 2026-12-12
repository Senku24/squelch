// Package config reads relay settings from the environment (services/relay/.env.example).
package config

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// Config is the relay configuration.
type Config struct {
	Addr            string        // RELAY_ADDR: public LL-HLS origin (behind the CDN)
	MetricsAddr     string        // RELAY_METRICS_ADDR: /metrics /healthz /readyz
	DatabaseURL     string        // DATABASE_URL: feed.legal_status
	RedisURL        string        // REDIS_URL: ingest feed leases
	InternalToken   string        // INTERNAL_TOKEN: Bearer for ingest's live stream
	SigningCurrent  string        // URL_SIGNING_KEY_CURRENT
	SigningPrevious string        // URL_SIGNING_KEY_PREVIOUS (optional)
	FFmpeg          string        // RELAY_FFMPEG: ffmpeg binary for the AAC fallback; "off" disables it
	FeedRefresh     time.Duration // RELAY_FEED_REFRESH: legal-live re-read interval, default 10s
	JitterMs        int64         // RELAY_JITTER_MS: default 200 (contract)
	Retention       time.Duration // RELAY_RETENTION: default 120s (contract)
	LogLevel        string        // LOG_LEVEL: debug | info | warn | error
}

// FromEnv reads and validates the configuration.
func FromEnv() (*Config, error) { return Load(os.Getenv) }

// Load reads the configuration through getenv (tests pass a map).
func Load(getenv func(string) string) (*Config, error) {
	get := func(k, def string) string {
		if v := strings.TrimSpace(getenv(k)); v != "" {
			return v
		}
		return def
	}
	c := &Config{
		Addr:            get("RELAY_ADDR", ":8088"),
		MetricsAddr:     get("RELAY_METRICS_ADDR", "127.0.0.1:9112"),
		DatabaseURL:     get("DATABASE_URL", ""),
		RedisURL:        get("REDIS_URL", ""),
		InternalToken:   get("INTERNAL_TOKEN", ""),
		SigningCurrent:  get("URL_SIGNING_KEY_CURRENT", ""),
		SigningPrevious: get("URL_SIGNING_KEY_PREVIOUS", ""),
		FFmpeg:          get("RELAY_FFMPEG", "ffmpeg"),
		LogLevel:        get("LOG_LEVEL", "info"),
	}
	var errs []error
	dur := func(k, def string, minV, maxV time.Duration) time.Duration {
		d, err := time.ParseDuration(get(k, def))
		if err != nil || d < minV || d > maxV {
			errs = append(errs, fmt.Errorf("%s: want a duration in [%s, %s]", k, minV, maxV))
		}
		return d
	}
	// The kill switch must stop playback within 60 s (contracts/relay.md §4, L3).
	c.FeedRefresh = dur("RELAY_FEED_REFRESH", "10s", time.Second, 30*time.Second)
	c.Retention = dur("RELAY_RETENTION", "120s", 80*time.Second, 10*time.Minute)
	j, err := time.ParseDuration(get("RELAY_JITTER_MS", "200") + "ms")
	if err != nil || j < 0 || j > 2*time.Second {
		errs = append(errs, errors.New("RELAY_JITTER_MS: want an integer in [0, 2000]"))
	}
	c.JitterMs = j.Milliseconds()
	for _, kv := range [][2]string{
		{"DATABASE_URL", c.DatabaseURL}, {"REDIS_URL", c.RedisURL}, {"INTERNAL_TOKEN", c.InternalToken},
		{"URL_SIGNING_KEY_CURRENT", c.SigningCurrent},
	} {
		if kv[1] == "" {
			errs = append(errs, fmt.Errorf("%s is required", kv[0]))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return c, nil
}

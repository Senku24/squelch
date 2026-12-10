// Package config reads fusion settings from the environment (services/fusion/.env.example).
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/squelch/squelch/services/fusion/internal/adsblol"
)

// Config is the fusion configuration.
type Config struct {
	DatabaseURL string        // DATABASE_URL
	Brokers     []string      // KAFKA_BROKERS (comma separated)
	MetricsAddr string        // FUSION_METRICS_ADDR: /metrics /healthz /readyz
	Group       string        // FUSION_GROUP: consumer group on positions.raw
	RawTopic    string        // FUSION_TOPIC_RAW (default positions.raw)
	FusedTopic  string        // FUSION_TOPIC_FUSED (default positions.fused)
	FromStart   bool          // FUSION_FROM_START: a new group reads positions.raw from the earliest fix
	StaleAfter  time.Duration // FUSION_STALE_AFTER: track gap/expiry (default 60s)

	ADSBLolBase     string         // ADSBLOL_BASE_URL (default https://api.adsb.lol)
	ADSBLolKey      string         // ADSBLOL_API_KEY (x-api-key)
	ADSBLolAreas    []adsblol.Area // ADSBLOL_AREAS: "KSFO:37.6213,-122.3790,40;KJFK:40.6413,-73.7781,40" (empty: off)
	ADSBLolBudget   int            // ADSBLOL_DAILY_BUDGET: requests per day the key allows (default 7200)
	ADSBLolMinEvery time.Duration  // ADSBLOL_MIN_INTERVAL: never poll faster than this (default 5s)
	BreakerCooldown time.Duration  // ADSBLOL_BREAKER_COOLDOWN: first open period (default 30s; doubles to 10m)

	BlocklistRefresh time.Duration // BLOCKLIST_REFRESH (default 60s)
	LADDSource       string        // LADD_SOURCE: https URL or file path of the FAA LADD CSV (empty: no import)
	LADDHour         int           // LADD_REFRESH_AT hh (UTC, default 03:30)
	LADDMinute       int
}

// Third-party ADS-B APIs whose terms forbid commercial use (CLAUDE.md non-negotiables).
var forbiddenHosts = []string{"opensky-network.org", "airplanes.live", "adsb.fi", "adsbexchange.com"}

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
		DatabaseURL: get("DATABASE_URL", ""),
		MetricsAddr: get("FUSION_METRICS_ADDR", "127.0.0.1:9114"),
		Group:       get("FUSION_GROUP", "fusion"),
		RawTopic:    get("FUSION_TOPIC_RAW", "positions.raw"),
		FusedTopic:  get("FUSION_TOPIC_FUSED", "positions.fused"),
		FromStart:   get("FUSION_FROM_START", "false") == "true",
		ADSBLolBase: strings.TrimRight(get("ADSBLOL_BASE_URL", "https://api.adsb.lol"), "/"),
		ADSBLolKey:  get("ADSBLOL_API_KEY", ""),
		LADDSource:  get("LADD_SOURCE", ""),
	}
	for _, b := range strings.Split(get("KAFKA_BROKERS", ""), ",") {
		if b = strings.TrimSpace(b); b != "" {
			c.Brokers = append(c.Brokers, b)
		}
	}
	var errs []error
	dur := func(k, def string) time.Duration {
		d, err := time.ParseDuration(get(k, def))
		if err != nil || d <= 0 {
			errs = append(errs, fmt.Errorf("%s: invalid duration", k))
		}
		return d
	}
	c.StaleAfter = dur("FUSION_STALE_AFTER", "60s")
	c.ADSBLolMinEvery = dur("ADSBLOL_MIN_INTERVAL", "5s")
	c.BreakerCooldown = dur("ADSBLOL_BREAKER_COOLDOWN", "30s")
	c.BlocklistRefresh = dur("BLOCKLIST_REFRESH", "60s")
	var err error
	if c.ADSBLolBudget, err = strconv.Atoi(get("ADSBLOL_DAILY_BUDGET", "7200")); err != nil || c.ADSBLolBudget <= 0 {
		errs = append(errs, errors.New("ADSBLOL_DAILY_BUDGET: positive integer required"))
	}
	if _, err := fmt.Sscanf(get("LADD_REFRESH_AT", "03:30"), "%d:%d", &c.LADDHour, &c.LADDMinute); err != nil ||
		c.LADDHour < 0 || c.LADDHour > 23 || c.LADDMinute < 0 || c.LADDMinute > 59 {
		errs = append(errs, errors.New("LADD_REFRESH_AT: want hh:mm (UTC)"))
	}
	if c.ADSBLolAreas, err = ParseAreas(get("ADSBLOL_AREAS", "")); err != nil {
		errs = append(errs, err)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return c, c.Validate()
}

// ParseAreas parses "NAME:lat,lon,radius_nm;...".
func ParseAreas(s string) ([]adsblol.Area, error) {
	var out []adsblol.Area
	for _, part := range strings.Split(s, ";") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		name, rest, ok := strings.Cut(part, ":")
		var a adsblol.Area
		if n, err := fmt.Sscanf(rest, "%f,%f,%f", &a.Lat, &a.Lon, &a.RadiusNM); !ok || err != nil || n != 3 {
			return nil, fmt.Errorf("ADSBLOL_AREAS: %q: want NAME:lat,lon,radius_nm", part)
		}
		a.Name = strings.TrimSpace(name)
		if a.Lat < -90 || a.Lat > 90 || a.Lon < -180 || a.Lon > 180 || a.RadiusNM <= 0 || a.RadiusNM > 250 {
			return nil, fmt.Errorf("ADSBLOL_AREAS: %q: lat/lon out of range or radius not in (0, 250] nm", part)
		}
		out = append(out, a)
	}
	return out, nil
}

// PollInterval spreads the daily request budget over the day (all areas share it).
func (c *Config) PollInterval() time.Duration {
	return max(c.ADSBLolMinEvery, 24*time.Hour/time.Duration(c.ADSBLolBudget))
}

// Validate checks required settings.
func (c *Config) Validate() error {
	var errs []error
	if c.DatabaseURL == "" {
		errs = append(errs, errors.New("DATABASE_URL is required"))
	}
	if len(c.Brokers) == 0 {
		errs = append(errs, errors.New("KAFKA_BROKERS is required"))
	}
	u, err := url.Parse(c.ADSBLolBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		errs = append(errs, errors.New("ADSBLOL_BASE_URL must be an http(s) URL"))
	} else {
		host := strings.ToLower(u.Hostname())
		for _, f := range forbiddenHosts {
			if host == f || strings.HasSuffix(host, "."+f) {
				errs = append(errs, fmt.Errorf("ADSBLOL_BASE_URL: %s is not allowed (non-commercial terms); use adsb.lol or own receivers", host))
			}
		}
	}
	if c.LADDSource != "" && strings.HasPrefix(c.LADDSource, "http://") {
		errs = append(errs, errors.New("LADD_SOURCE must be https or a file path"))
	}
	return errors.Join(errs...)
}

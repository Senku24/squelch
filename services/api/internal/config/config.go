// Package config reads the API's environment (see .env.example).
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config is the API configuration.
type Config struct {
	Addr        string   // API_ADDR
	MetricsAddr string   // API_METRICS_ADDR: /metrics /healthz /readyz
	DatabaseURL string   // DATABASE_URL
	RedisURL    string   // REDIS_URL
	Brokers     []string // KAFKA_BROKERS: outbox drain target (optional in dev)

	JWTKey         string        // JWT_SIGNING_KEY (>= 32 bytes)
	JWTKeyPrevious string        // JWT_SIGNING_KEY_PREVIOUS: still accepted for verification
	AccessTTL      time.Duration // API_ACCESS_TTL, default 15m (A1)
	RefreshTTL     time.Duration // API_REFRESH_TTL, default 60 days

	URLKeyCurrent  string // URL_SIGNING_KEY_CURRENT (shared with the relay)
	URLKeyPrevious string // URL_SIGNING_KEY_PREVIOUS
	RelayURL       string // RELAY_PUBLIC_URL: CDN/origin base for /v1/live/...

	S3Endpoint, S3Bucket, S3AccessKey, S3SecretKey, S3Region string        // audio URLs for history
	S3PublicEndpoint                                         string        // S3_PUBLIC_ENDPOINT: host clients use (default S3_ENDPOINT)
	AudioURLTTL                                              time.Duration // AUDIO_URL_TTL, default 15m

	AppleClientIDs  []string // APPLE_CLIENT_IDS: accepted aud for Sign in with Apple
	GoogleClientIDs []string // GOOGLE_CLIENT_IDS: accepted aud for Google Sign-In

	CountryHeader  string // TRUSTED_COUNTRY_HEADER: IP-country header set by the CDN (e.g. CF-IPCountry)
	ClientIPHeader string // TRUSTED_CLIENT_IP_HEADER: client IP header set by the CDN/LB (rate limits)
	RateLimit      int    // API_RATE_LIMIT_PER_MIN per user (or IP when anonymous), default 600
	SessionLimit   int    // API_SESSION_RATE_LIMIT_PER_MIN per IP for POST /session, default 30

	RevenueCatWebhookSecret string        // REVENUECAT_WEBHOOK_SECRET
	RevenueCatAPIKey        string        // REVENUECAT_API_KEY
	RevenueCatAPIBase       string        // REVENUECAT_API_BASE (tests/staging)
	ReconcileEvery          time.Duration // ENTITLEMENT_RECONCILE_EVERY

	// WebSocket positions (WP7)
	WSFreeDelay    time.Duration // WS_FREE_DELAY, default 60s: free positions delay (whole seconds; match the d60 rendition)
	WSHomeRadiusNM float64       // WS_HOME_RADIUS_NM, default 30: free real-time radius around the home airport
	BlocklistEvery time.Duration // BLOCKLIST_REFRESH_EVERY, default 60s

	Replay ReplayConfig // WP9/WP12: clips, clip worker, retention, Learn ATC content
	// Events, follow, admin (WP10/WP11): see extra.go
	Extra
}

// ReplayConfig is WP9 (replay, clips, retention) and WP12 (Learn ATC content) configuration.
type ReplayConfig struct {
	ClipShareBaseURL  string        // CLIP_SHARE_BASE_URL: apps/web-share origin (share_url = base + /c/{slug})
	ClipURLTTL        time.Duration // CLIP_URL_TTL, default 1h
	ClipTTLFree       time.Duration // CLIP_TTL_FREE, default 720h (30 days)
	ClipTTLPremium    time.Duration // CLIP_TTL_PREMIUM, default 2160h (90 days)
	ClipDailyFree     int           // CLIP_DAILY_LIMIT_FREE, default 5
	ClipDailyPremium  int           // CLIP_DAILY_LIMIT_PREMIUM, default 50
	ClipWorker        bool          // CLIP_WORKER_ENABLED: render clips in this process (needs ffmpeg), default false
	ClipConcurrency   int           // CLIP_WORKER_CONCURRENCY, default 1
	FFmpeg            string        // FFMPEG_PATH, default ffmpeg
	FontsDir          string        // CLIP_FONTS_DIR: Bangers/Inter for captioned video
	AppName           string        // APP_NAME: wordmark on clip videos (rename-safe), default Squelch
	Retention         bool          // RETENTION_ENABLED: run the daily retention cron here, default true
	RetentionEvery    time.Duration // RETENTION_EVERY, default 24h
	AudioRetention    time.Duration // AUDIO_RETENTION, default 720h (30 days)
	OrphanMinAge      time.Duration // ORPHAN_MIN_AGE, default 24h
	LessonAudioPrefix string        // LESSON_AUDIO_PREFIX, default lessons/
	LessonURLTTL      time.Duration // LESSON_URL_TTL, default 1h
	ContentDir        string        // CONTENT_DIR: load content/ (lessons, stamps) at startup when set
	TelephonyCSV      string        // TELEPHONY_CSV: data/telephony.csv loaded with the content
}

// FromEnv reads and validates the configuration.
func FromEnv() (*Config, error) { return Load(os.Getenv) }

// Load reads the configuration through getenv.
func Load(getenv func(string) string) (*Config, error) { return load(getenv, true) }

// LoadJob reads the configuration for the background jobs (cmd/clipworker, cmd/retention,
// cmd/contentload, cmd/blockaudit): only DATABASE_URL is required; S3 when the job uses it.
func LoadJob(getenv func(string) string) (*Config, error) { return load(getenv, false) }

func load(getenv func(string) string, api bool) (*Config, error) {
	get := func(k, def string) string {
		if v := strings.TrimSpace(getenv(k)); v != "" {
			return v
		}
		return def
	}
	list := func(k string) []string {
		var out []string
		for _, v := range strings.Split(get(k, ""), ",") {
			if v = strings.TrimSpace(v); v != "" {
				out = append(out, v)
			}
		}
		return out
	}
	var errs []error
	dur := func(k, def string) time.Duration {
		d, err := time.ParseDuration(get(k, def))
		if err != nil || d <= 0 {
			errs = append(errs, fmt.Errorf("%s: invalid duration", k))
		}
		return d
	}
	num := func(k string, def int) int {
		n, err := strconv.Atoi(get(k, strconv.Itoa(def)))
		if err != nil || n <= 0 {
			errs = append(errs, fmt.Errorf("%s: invalid number", k))
		}
		return n
	}
	float := func(k string, def float64) float64 {
		n, err := strconv.ParseFloat(get(k, strconv.FormatFloat(def, 'f', -1, 64)), 64)
		if err != nil || n <= 0 || n != n {
			errs = append(errs, fmt.Errorf("%s: invalid number", k))
		}
		return n
	}
	c := &Config{
		Addr:                    get("API_ADDR", ":8080"),
		MetricsAddr:             get("API_METRICS_ADDR", "127.0.0.1:9113"),
		DatabaseURL:             get("DATABASE_URL", ""),
		RedisURL:                get("REDIS_URL", ""),
		Brokers:                 list("KAFKA_BROKERS"),
		JWTKey:                  get("JWT_SIGNING_KEY", ""),
		JWTKeyPrevious:          get("JWT_SIGNING_KEY_PREVIOUS", ""),
		AccessTTL:               dur("API_ACCESS_TTL", "15m"),
		RefreshTTL:              dur("API_REFRESH_TTL", "1440h"),
		URLKeyCurrent:           get("URL_SIGNING_KEY_CURRENT", ""),
		URLKeyPrevious:          get("URL_SIGNING_KEY_PREVIOUS", ""),
		RelayURL:                strings.TrimRight(get("RELAY_PUBLIC_URL", "http://localhost:8088"), "/"),
		S3Endpoint:              get("S3_ENDPOINT", ""),
		S3Bucket:                get("S3_BUCKET", ""),
		S3AccessKey:             get("S3_ACCESS_KEY", ""),
		S3SecretKey:             get("S3_SECRET_KEY", ""),
		S3Region:                get("S3_REGION", "us-east-1"),
		AudioURLTTL:             dur("AUDIO_URL_TTL", "15m"),
		AppleClientIDs:          list("APPLE_CLIENT_IDS"),
		GoogleClientIDs:         list("GOOGLE_CLIENT_IDS"),
		CountryHeader:           get("TRUSTED_COUNTRY_HEADER", ""),
		ClientIPHeader:          get("TRUSTED_CLIENT_IP_HEADER", ""),
		RateLimit:               num("API_RATE_LIMIT_PER_MIN", 600),
		SessionLimit:            num("API_SESSION_RATE_LIMIT_PER_MIN", 30),
		RevenueCatWebhookSecret: get("REVENUECAT_WEBHOOK_SECRET", ""),
		RevenueCatAPIKey:        get("REVENUECAT_API_KEY", ""),
		RevenueCatAPIBase:       get("REVENUECAT_API_BASE", ""),
		ReconcileEvery:          dur("ENTITLEMENT_RECONCILE_EVERY", "24h"),
		WSFreeDelay:             dur("WS_FREE_DELAY", "60s"),
		WSHomeRadiusNM:          float("WS_HOME_RADIUS_NM", 30),
		BlocklistEvery:          dur("BLOCKLIST_REFRESH_EVERY", "60s"),
	}
	c.S3PublicEndpoint = get("S3_PUBLIC_ENDPOINT", c.S3Endpoint)
	var extraErrs []error
	c.Extra, extraErrs = loadExtra(get, list, dur)
	errs = append(errs, extraErrs...)
	boolean := func(k string, def bool) bool {
		v, err := strconv.ParseBool(get(k, strconv.FormatBool(def)))
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: invalid boolean", k))
		}
		return v
	}
	c.Replay = ReplayConfig{
		ClipShareBaseURL:  strings.TrimRight(get("CLIP_SHARE_BASE_URL", "http://localhost:3000"), "/"),
		ClipURLTTL:        dur("CLIP_URL_TTL", "1h"),
		ClipTTLFree:       dur("CLIP_TTL_FREE", "720h"),
		ClipTTLPremium:    dur("CLIP_TTL_PREMIUM", "2160h"),
		ClipDailyFree:     num("CLIP_DAILY_LIMIT_FREE", 5),
		ClipDailyPremium:  num("CLIP_DAILY_LIMIT_PREMIUM", 50),
		ClipWorker:        boolean("CLIP_WORKER_ENABLED", false),
		ClipConcurrency:   num("CLIP_WORKER_CONCURRENCY", 1),
		FFmpeg:            get("FFMPEG_PATH", "ffmpeg"),
		FontsDir:          get("CLIP_FONTS_DIR", ""),
		AppName:           get("APP_NAME", "Squelch"),
		Retention:         boolean("RETENTION_ENABLED", true),
		RetentionEvery:    dur("RETENTION_EVERY", "24h"),
		AudioRetention:    dur("AUDIO_RETENTION", "720h"),
		OrphanMinAge:      dur("ORPHAN_MIN_AGE", "24h"),
		LessonAudioPrefix: get("LESSON_AUDIO_PREFIX", "lessons/"),
		LessonURLTTL:      dur("LESSON_URL_TTL", "1h"),
		ContentDir:        get("CONTENT_DIR", ""),
		TelephonyCSV:      get("TELEPHONY_CSV", ""),
	}
	if !strings.HasSuffix(c.Replay.LessonAudioPrefix, "/") {
		c.Replay.LessonAudioPrefix += "/"
	}
	if c.Replay.AudioRetention > 0 && c.Replay.AudioRetention < 24*time.Hour {
		errs = append(errs, errors.New("AUDIO_RETENTION must be at least 24h"))
	}
	if u, err := url.Parse(c.Replay.ClipShareBaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		errs = append(errs, errors.New("CLIP_SHARE_BASE_URL must be an http(s) URL"))
	}
	if api {
		if err := c.validate(); err != nil {
			errs = append(errs, err)
		}
	} else if c.DatabaseURL == "" {
		errs = append(errs, errors.New("DATABASE_URL is required"))
	}
	if err := c.Extra.validate(); err != nil {
		errs = append(errs, err)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Config) validate() error {
	var errs []error
	for k, v := range map[string]string{
		"DATABASE_URL": c.DatabaseURL, "REDIS_URL": c.RedisURL, "URL_SIGNING_KEY_CURRENT": c.URLKeyCurrent,
		"S3_ENDPOINT": c.S3Endpoint, "S3_BUCKET": c.S3Bucket, "REVENUECAT_WEBHOOK_SECRET": c.RevenueCatWebhookSecret,
	} {
		if v == "" {
			errs = append(errs, fmt.Errorf("%s is required", k))
		}
	}
	if len(c.JWTKey) < 32 {
		errs = append(errs, errors.New("JWT_SIGNING_KEY must be at least 32 bytes"))
	}
	if c.JWTKeyPrevious != "" && len(c.JWTKeyPrevious) < 32 {
		errs = append(errs, errors.New("JWT_SIGNING_KEY_PREVIOUS must be at least 32 bytes"))
	}
	if c.WSFreeDelay > 0 && c.WSFreeDelay%time.Second != 0 {
		errs = append(errs, errors.New("WS_FREE_DELAY must be whole seconds"))
	}
	if u, err := url.Parse(c.RelayURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		errs = append(errs, errors.New("RELAY_PUBLIC_URL must be an http(s) URL"))
	}
	return errors.Join(errs...)
}

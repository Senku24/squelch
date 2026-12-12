// Package config reads notifier settings from the environment (services/notifier/.env.example).
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Roles a notifier process can run. One binary, scaled per role in production.
const (
	RoleFanout = "fanout" // events.confirmed -> push.requests
	RoleSender = "sender" // push.requests -> APNs / FCM
	RoleTrial  = "trial"  // entitlement.changes -> scheduled_push -> push.requests (leader drains)
)

var allRoles = []string{RoleFanout, RoleSender, RoleTrial}

// Config is the notifier configuration.
type Config struct {
	DatabaseURL string   // DATABASE_URL
	Brokers     []string // KAFKA_BROKERS (comma separated)
	MetricsAddr string   // NOTIFIER_METRICS_ADDR: /metrics /healthz /readyz
	Roles       []string // NOTIFIER_ROLES (default fanout,sender,trial)
	GroupPrefix string   // NOTIFIER_GROUP_PREFIX: groups <prefix>-fanout, <prefix>-sender, <prefix>-trial

	EventsTopic       string // NOTIFIER_TOPIC_EVENTS (events.confirmed)
	PushTopic         string // NOTIFIER_TOPIC_PUSH (push.requests)
	EntitlementsTopic string // NOTIFIER_TOPIC_ENTITLEMENTS (entitlement.changes)
	FromStart         bool   // NOTIFIER_FROM_START: a brand-new group reads from the earliest record

	MaxEventAge     time.Duration // NOTIFIER_MAX_EVENT_AGE: never push events published longer ago (30m)
	MaxPushAge      time.Duration // NOTIFIER_MAX_PUSH_AGE: drop event push.requests older than this (1h)
	SendConcurrency int           // NOTIFIER_SEND_CONCURRENCY: push.requests handled in parallel (32)
	SendRate        float64       // NOTIFIER_SEND_RATE: device sends per second per process (500)
	SchedulerEvery  time.Duration // NOTIFIER_SCHEDULER_EVERY: scheduled_push drain period (1m)
	DefaultDailyCap int           // NOTIFIER_DEFAULT_DAILY_CAP when flag daily_push_cap is missing (5)

	AppName        string // APP_NAME (rename in one place)
	DeepLinkScheme string // DEEP_LINK_SCHEME (squelch -> squelch://event/{id})

	DryRun bool // PUSH_DRY_RUN: log instead of sending even when credentials exist

	APNsKeyID   string // APNS_KEY_ID
	APNsTeamID  string // APNS_TEAM_ID
	APNsKey     []byte // APNS_KEY: .p8 PEM contents, base64 of it, or a file path
	APNsTopic   string // APNS_TOPIC: the iOS bundle id
	APNsEnv     string // APNS_ENV: sandbox | production
	APNsBaseURL string // APNS_BASE_URL: override (tests); default from APNS_ENV

	FCMServiceAccount []byte // FCM_SERVICE_ACCOUNT: JSON contents, base64 of it, or a file path
	FCMBaseURL        string // FCM_BASE_URL (https://fcm.googleapis.com)
	FCMTokenURL       string // FCM_TOKEN_URL: override of the service account token_uri (tests)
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
		DatabaseURL:       get("DATABASE_URL", ""),
		MetricsAddr:       get("NOTIFIER_METRICS_ADDR", "127.0.0.1:9117"),
		GroupPrefix:       get("NOTIFIER_GROUP_PREFIX", "notifier"),
		EventsTopic:       get("NOTIFIER_TOPIC_EVENTS", "events.confirmed"),
		PushTopic:         get("NOTIFIER_TOPIC_PUSH", "push.requests"),
		EntitlementsTopic: get("NOTIFIER_TOPIC_ENTITLEMENTS", "entitlement.changes"),
		FromStart:         get("NOTIFIER_FROM_START", "true") == "true",
		AppName:           get("APP_NAME", "Squelch"),
		DeepLinkScheme:    get("DEEP_LINK_SCHEME", "squelch"),
		DryRun:            get("PUSH_DRY_RUN", "false") == "true",
		APNsKeyID:         get("APNS_KEY_ID", ""),
		APNsTeamID:        get("APNS_TEAM_ID", ""),
		APNsTopic:         get("APNS_TOPIC", "com.example.squelch"),
		APNsEnv:           get("APNS_ENV", "sandbox"),
		APNsBaseURL:       strings.TrimRight(get("APNS_BASE_URL", ""), "/"),
		FCMBaseURL:        strings.TrimRight(get("FCM_BASE_URL", "https://fcm.googleapis.com"), "/"),
		FCMTokenURL:       get("FCM_TOKEN_URL", ""),
	}
	for _, b := range strings.Split(get("KAFKA_BROKERS", ""), ",") {
		if b = strings.TrimSpace(b); b != "" {
			c.Brokers = append(c.Brokers, b)
		}
	}
	var errs []error
	for _, r := range strings.Split(get("NOTIFIER_ROLES", strings.Join(allRoles, ",")), ",") {
		r = strings.ToLower(strings.TrimSpace(r))
		switch {
		case r == "":
		case !slices.Contains(allRoles, r):
			errs = append(errs, fmt.Errorf("NOTIFIER_ROLES: unknown role %q (want fanout, sender, trial)", r))
		case !slices.Contains(c.Roles, r):
			c.Roles = append(c.Roles, r)
		}
	}
	dur := func(k, def string) time.Duration {
		d, err := time.ParseDuration(get(k, def))
		if err != nil || d <= 0 {
			errs = append(errs, fmt.Errorf("%s: invalid duration", k))
		}
		return d
	}
	posInt := func(k, def string, lo, hi int) int {
		n, err := strconv.Atoi(get(k, def))
		if err != nil || n < lo || n > hi {
			errs = append(errs, fmt.Errorf("%s: integer in [%d, %d] required", k, lo, hi))
		}
		return n
	}
	c.MaxEventAge = dur("NOTIFIER_MAX_EVENT_AGE", "30m")
	c.MaxPushAge = dur("NOTIFIER_MAX_PUSH_AGE", "1h")
	c.SchedulerEvery = dur("NOTIFIER_SCHEDULER_EVERY", "1m")
	c.SendConcurrency = posInt("NOTIFIER_SEND_CONCURRENCY", "32", 1, 1024)
	c.DefaultDailyCap = posInt("NOTIFIER_DEFAULT_DAILY_CAP", "5", 0, 20)
	if r, err := strconv.ParseFloat(get("NOTIFIER_SEND_RATE", "500"), 64); err != nil || r <= 0 {
		errs = append(errs, errors.New("NOTIFIER_SEND_RATE: positive number required"))
	} else {
		c.SendRate = r
	}
	var err error
	if c.APNsKey, err = secretValue(getenv("APNS_KEY")); err != nil {
		errs = append(errs, fmt.Errorf("APNS_KEY: %w", err))
	}
	if c.FCMServiceAccount, err = secretValue(getenv("FCM_SERVICE_ACCOUNT")); err != nil {
		errs = append(errs, fmt.Errorf("FCM_SERVICE_ACCOUNT: %w", err))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return c, c.Validate()
}

// secretValue accepts inline PEM/JSON, base64 of it, or a file path. Empty stays empty.
func secretValue(v string) ([]byte, error) {
	v = strings.TrimSpace(v)
	switch {
	case v == "":
		return nil, nil
	case strings.HasPrefix(v, "-----BEGIN") || strings.HasPrefix(v, "{"):
		// Env files often carry PEM newlines as literal \n.
		return []byte(strings.ReplaceAll(v, `\n`, "\n")), nil
	}
	if b, err := os.ReadFile(v); err == nil {
		return b, nil
	}
	b, err := base64.StdEncoding.DecodeString(v)
	if err != nil {
		return nil, errors.New("want inline PEM/JSON, base64 of it, or a readable file path")
	}
	return b, nil
}

// Has reports whether the role runs in this process.
func (c *Config) Has(role string) bool { return slices.Contains(c.Roles, role) }

// Group is the consumer group of a role.
func (c *Config) Group(role string) string { return c.GroupPrefix + "-" + role }

// APNsConfigured reports whether all APNs credentials are present.
func (c *Config) APNsConfigured() bool {
	return c.APNsKeyID != "" && c.APNsTeamID != "" && len(c.APNsKey) > 0
}

// FCMConfigured reports whether an FCM service account is present.
func (c *Config) FCMConfigured() bool { return len(c.FCMServiceAccount) > 0 }

// APNsURL is the APNs endpoint for APNS_ENV unless APNS_BASE_URL overrides it.
func (c *Config) APNsURL() string {
	if c.APNsBaseURL != "" {
		return c.APNsBaseURL
	}
	if c.APNsEnv == "production" {
		return "https://api.push.apple.com"
	}
	return "https://api.sandbox.push.apple.com"
}

// Validate checks required and consistent settings.
func (c *Config) Validate() error {
	var errs []error
	if c.DatabaseURL == "" {
		errs = append(errs, errors.New("DATABASE_URL is required"))
	}
	if len(c.Brokers) == 0 {
		errs = append(errs, errors.New("KAFKA_BROKERS is required"))
	}
	if len(c.Roles) == 0 {
		errs = append(errs, errors.New("NOTIFIER_ROLES: at least one role required"))
	}
	if c.APNsEnv != "sandbox" && c.APNsEnv != "production" {
		errs = append(errs, errors.New("APNS_ENV must be sandbox or production"))
	}
	set := 0
	for _, v := range []bool{c.APNsKeyID != "", c.APNsTeamID != "", len(c.APNsKey) > 0} {
		if v {
			set++
		}
	}
	if set != 0 && set != 3 {
		errs = append(errs, errors.New("APNS_KEY_ID, APNS_TEAM_ID and APNS_KEY must be set together"))
	}
	if c.APNsTopic == "" {
		errs = append(errs, errors.New("APNS_TOPIC (bundle id) is required"))
	}
	if !validScheme(c.DeepLinkScheme) {
		errs = append(errs, errors.New("DEEP_LINK_SCHEME must be a URL scheme like squelch"))
	}
	if strings.TrimSpace(c.AppName) == "" {
		errs = append(errs, errors.New("APP_NAME must not be blank"))
	}
	for k, v := range map[string]string{"APNS_BASE_URL": c.APNsBaseURL, "FCM_BASE_URL": c.FCMBaseURL, "FCM_TOKEN_URL": c.FCMTokenURL} {
		if v != "" && !secureURL(v) {
			errs = append(errs, fmt.Errorf("%s must be an https URL (http only for localhost)", k))
		}
	}
	return errors.Join(errs...)
}

func validScheme(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		ok := r >= 'a' && r <= 'z' || i > 0 && (r >= '0' && r <= '9' || r == '+' || r == '-' || r == '.')
		if !ok {
			return false
		}
	}
	return true
}

func secureURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	h := u.Hostname()
	return u.Scheme == "http" && (h == "localhost" || h == "127.0.0.1" || h == "::1")
}

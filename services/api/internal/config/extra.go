package config

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Extra is the WP10/WP11 configuration: admin SSO, follow/AutoSwitch, WebSocket fan-out and
// shedding, home feed. Kept in its own file so other work packages can extend Config without
// merge conflicts.
type Extra struct {
	AppEnv string // APP_ENV: development | test | staging | production

	// Admin SSO (docs/BACKEND.md §5): OIDC ID tokens from one issuer with a roles claim.
	AdminOIDCIssuer     string   // ADMIN_OIDC_ISSUER (empty: SSO disabled)
	AdminOIDCAudience   string   // ADMIN_OIDC_AUDIENCE: the admin client id
	AdminOIDCJWKSURL    string   // ADMIN_OIDC_JWKS_URL: default discovered from the issuer
	AdminRolesClaim     string   // ADMIN_OIDC_ROLES_CLAIM, default "roles"
	AdminEmailDomain    string   // ADMIN_EMAIL_DOMAIN: accepted email domain (or)
	AdminEmailAllowlist []string // ADMIN_EMAIL_ALLOWLIST: accepted emails
	AdminDevToken       string   // ADMIN_DEV_TOKEN: static dev-only token (refused when APP_ENV=production)

	// Follow / AutoSwitch (docs/BUSINESS_LOGIC.md §2)
	FollowSwitchGrace     time.Duration // FOLLOW_SWITCH_GRACE, default 2s after the last transmission on the current feed
	FollowHysteresis      int           // FOLLOW_HYSTERESIS, default 3 consecutive position updates
	FollowSpeechLock      time.Duration // FOLLOW_SPEECH_LOCK, default 5m: predictions cannot undo a heard handoff
	FollowHandoffWindow   time.Duration // FOLLOW_HANDOFF_WINDOW, default 30s: "heard elsewhere" window
	FollowLostAfter       time.Duration // FOLLOW_LOST_AFTER, default 60s without a position
	FollowFacilityRefresh time.Duration // FOLLOW_FACILITY_REFRESH, default 60s

	// WebSocket fan-out (contracts/websocket.md)
	WSLiveQueue          int // WS_LIVE_QUEUE, default 64 caption/highlight/status frames per connection
	WSShedCaptionsConns  int // WS_SHED_CAPTIONS_CONNS: stop captions above this many connections (0 off)
	WSShedPositionsConns int // WS_SHED_POSITIONS_CONNS: also thin positions to 0.2 Hz above this (0 off)

	HomeFeedCacheTTL time.Duration // HOME_FEED_CACHE_TTL, default 15s
}

// IsProduction reports APP_ENV=production.
func (e Extra) IsProduction() bool { return strings.EqualFold(e.AppEnv, "production") }

func loadExtra(get func(k, def string) string, list func(k string) []string, dur func(k, def string) time.Duration) (Extra, []error) {
	var errs []error
	nonneg := func(k string, def int) int {
		n, err := strconv.Atoi(get(k, strconv.Itoa(def)))
		if err != nil || n < 0 {
			errs = append(errs, fmt.Errorf("%s: invalid number", k))
		}
		return n
	}
	e := Extra{
		AppEnv:                strings.ToLower(get("APP_ENV", "development")),
		AdminOIDCIssuer:       strings.TrimRight(get("ADMIN_OIDC_ISSUER", ""), "/"),
		AdminOIDCAudience:     get("ADMIN_OIDC_AUDIENCE", ""),
		AdminOIDCJWKSURL:      get("ADMIN_OIDC_JWKS_URL", ""),
		AdminRolesClaim:       get("ADMIN_OIDC_ROLES_CLAIM", "roles"),
		AdminEmailDomain:      strings.ToLower(strings.TrimPrefix(get("ADMIN_EMAIL_DOMAIN", ""), "@")),
		AdminEmailAllowlist:   list("ADMIN_EMAIL_ALLOWLIST"),
		AdminDevToken:         get("ADMIN_DEV_TOKEN", ""),
		FollowSwitchGrace:     dur("FOLLOW_SWITCH_GRACE", "2s"),
		FollowHysteresis:      nonneg("FOLLOW_HYSTERESIS", 3),
		FollowSpeechLock:      dur("FOLLOW_SPEECH_LOCK", "5m"),
		FollowHandoffWindow:   dur("FOLLOW_HANDOFF_WINDOW", "30s"),
		FollowLostAfter:       dur("FOLLOW_LOST_AFTER", "60s"),
		FollowFacilityRefresh: dur("FOLLOW_FACILITY_REFRESH", "60s"),
		WSLiveQueue:           nonneg("WS_LIVE_QUEUE", 64),
		WSShedCaptionsConns:   nonneg("WS_SHED_CAPTIONS_CONNS", 0),
		WSShedPositionsConns:  nonneg("WS_SHED_POSITIONS_CONNS", 0),
		HomeFeedCacheTTL:      dur("HOME_FEED_CACHE_TTL", "15s"),
	}
	return e, errs
}

func (e Extra) validate() error {
	var errs []error
	switch e.AppEnv {
	case "development", "test", "staging", "production":
	default:
		errs = append(errs, errors.New("APP_ENV must be development, test, staging or production"))
	}
	if e.AdminDevToken != "" {
		if e.IsProduction() {
			errs = append(errs, errors.New("ADMIN_DEV_TOKEN must not be set when APP_ENV=production"))
		}
		if len(e.AdminDevToken) < 32 {
			errs = append(errs, errors.New("ADMIN_DEV_TOKEN must be at least 32 characters"))
		}
	}
	if e.AdminOIDCIssuer != "" {
		if u, err := url.Parse(e.AdminOIDCIssuer); err != nil || u.Scheme != "https" && !(u.Scheme == "http" && !e.IsProduction()) || u.Host == "" {
			errs = append(errs, errors.New("ADMIN_OIDC_ISSUER must be an https URL"))
		}
		if e.AdminOIDCAudience == "" {
			errs = append(errs, errors.New("ADMIN_OIDC_AUDIENCE is required with ADMIN_OIDC_ISSUER"))
		}
		if e.AdminEmailDomain == "" && len(e.AdminEmailAllowlist) == 0 {
			errs = append(errs, errors.New("ADMIN_EMAIL_DOMAIN or ADMIN_EMAIL_ALLOWLIST is required with ADMIN_OIDC_ISSUER"))
		}
	}
	if e.FollowHysteresis < 1 {
		errs = append(errs, errors.New("FOLLOW_HYSTERESIS must be at least 1"))
	}
	if e.WSLiveQueue < 4 {
		errs = append(errs, errors.New("WS_LIVE_QUEUE must be at least 4"))
	}
	if e.WSShedPositionsConns > 0 && e.WSShedCaptionsConns > e.WSShedPositionsConns {
		errs = append(errs, errors.New("WS_SHED_CAPTIONS_CONNS must not exceed WS_SHED_POSITIONS_CONNS (captions shed first)"))
	}
	return errors.Join(errs...)
}

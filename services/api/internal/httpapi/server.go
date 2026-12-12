// Package httpapi implements the public REST API (contracts/openapi.yaml) for WP6: sessions,
// config, feeds, stream grants, history with tier windows and the replay quota, home feed.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/minio/minio-go/v7"
	"github.com/redis/go-redis/v9"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/packages/edgekit/urlsign"
	"github.com/squelch/squelch/services/api/internal/auth"
	"github.com/squelch/squelch/services/api/internal/objstore"
	"github.com/squelch/squelch/services/api/internal/problem"
	"github.com/squelch/squelch/services/api/internal/ratelimit"
	"github.com/squelch/squelch/services/api/internal/store"
	"github.com/squelch/squelch/services/api/internal/telemetry"
)

// Deps wires the server.
type Deps struct {
	Store     *store.PG
	Tokens    *auth.Tokens
	Identity  *auth.Verifier
	Limiter   *ratelimit.Limiter
	Signer    *urlsign.Signer
	RelayURL  string
	S3        *minio.Client // presigns audio URLs (no network call)
	S3Bucket  string
	AudioTTL  time.Duration
	Webhook   http.Handler                                   // RevenueCat
	WS        http.Handler                                   // GET /v1/ws gateway (not in openapi); nil: 404
	Reconcile func(ctx context.Context, userID string) error // best effort on session refresh; may be nil

	RefreshTTL     time.Duration
	CountryHeader  string // trusted IP-country header from the CDN
	ClientIPHeader string // trusted client-IP header from the CDN/LB (empty: RemoteAddr)
	RateLimit      int
	SessionLimit   int
	Log            *slog.Logger
	Now            func() time.Time

	// WP9/WP12/WP15: replay positions, clips, search, Learn ATC, logbook, privacy.
	Redis   redis.UniversalClient // Idempotency-Key store (24 h); nil: the database alone keeps clips idempotent
	Objects *objstore.Store       // internal S3: lesson manifests, clip object deletion; nil: skipped
	Clips   ClipConfig
	Lessons LessonConfig
	// WP10/WP11 (admin.go, events.go, homefeed.go, alerts.go, follow.go). All optional.
	Admin        *auth.AdminVerifier // /v1/admin/* SSO; nil: admin refused
	Follow       FollowReader        // AutoSwitch engine; nil: follow unavailable (503)
	FreeFollow   FreeFollowMeter     // free follow allowance; nil: free users get 402
	HomeCacheTTL time.Duration       // home feed cache (0: 15 s)
}

// Server implements contracts.ServerInterface.
type Server struct {
	contracts.Unimplemented
	d    Deps
	x    *extras // caches for WP9/WP12 handlers
	home *homeCache
}

// New returns the server.
func New(d Deps) *Server {
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.HomeCacheTTL <= 0 {
		d.HomeCacheTTL = 15 * time.Second
	}
	x := newExtras(&d) // fills WP9/WP12 config defaults first
	return &Server{d: d, x: x, home: newHomeCache()}
}

// Handler returns the API: /v1/... routes with metrics, tracing, auth and rate limiting.
func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(telemetry.Middleware, middleware.Recoverer, s.authenticate, s.rateLimit)
	r.NotFound(func(w http.ResponseWriter, _ *http.Request) {
		problem.Write(w, http.StatusNotFound, problem.NotFound, "")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, _ *http.Request) {
		problem.Write(w, http.StatusMethodNotAllowed, problem.InvalidRequest, "method not allowed")
	})
	if s.d.WS != nil {
		r.Method(http.MethodGet, wsPath, s.d.WS) // authenticates the token itself (query or header)
	}
	return contracts.HandlerWithOptions(s, contracts.ChiServerOptions{
		BaseURL: "/v1", BaseRouter: r,
		ErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, err error) {
			problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, err.Error())
		},
	})
}

const wsPath = "/v1/ws"

func public(r *http.Request) bool {
	p := strings.TrimPrefix(r.URL.Path, "/v1")
	return (p == "/session" && r.Method == http.MethodPost) || strings.HasPrefix(p, "/webhooks/") ||
		(strings.HasPrefix(p, "/clips/") && r.Method == http.MethodGet) ||
		(strings.HasPrefix(p, "/share/") && r.Method == http.MethodGet) ||
		(r.URL.Path == wsPath && r.Method == http.MethodGet) // the gateway checks ?token= itself
}

func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isAdminPath(r) { // SSO principal, not the app session (admin.go)
			s.adminAuthenticate(w, r, next)
			return
		}
		if tok := auth.Bearer(r); tok != "" && !strings.HasPrefix(r.URL.Path, "/v1/webhooks/") && r.URL.Path != wsPath {
			c, err := s.d.Tokens.Verify(tok)
			if err != nil {
				problem.Write(w, http.StatusUnauthorized, problem.Unauthorized, "access token invalid or expired; refresh the session")
				return
			}
			r = r.WithContext(auth.WithClaims(r.Context(), c))
		} else if !public(r) {
			problem.Write(w, http.StatusUnauthorized, problem.Unauthorized, "bearer token required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) clientIP(r *http.Request) string {
	if s.d.ClientIPHeader != "" {
		if v := strings.TrimSpace(strings.Split(r.Header.Get(s.d.ClientIPHeader), ",")[0]); v != "" {
			return v
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) rateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.d.Limiter == nil || strings.HasPrefix(r.URL.Path, "/v1/webhooks/") {
			next.ServeHTTP(w, r)
			return
		}
		class, key, limit := "user", "", s.d.RateLimit
		if c := auth.FromContext(r.Context()); c != nil {
			key = "u:" + c.UserID()
		} else {
			key = "ip:" + s.clientIP(r)
		}
		if r.URL.Path == "/v1/session" {
			class, key, limit = "session", "s:"+s.clientIP(r), s.d.SessionLimit
		}
		ok, retry, err := s.d.Limiter.Allow(r.Context(), key, limit)
		if err != nil {
			s.d.Log.Warn("rate limiter unavailable; allowing", "err", err)
		}
		if !ok {
			telemetry.RateLimited.WithLabelValues(class).Inc()
			problem.New(http.StatusTooManyRequests, problem.RateLimited, "slow down").WithRetryAfter(retry).Write(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 64<<10))
	return dec.Decode(v)
}

// internalError logs and answers 503 (a dependency failed; the client retries).
func (s *Server) internalError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	s.d.Log.Error("request failed", "path", r.URL.Path, "err", err)
	problem.New(http.StatusServiceUnavailable, problem.Unavailable, "try again shortly").WithRetryAfter(2 * time.Second).Write(w)
}

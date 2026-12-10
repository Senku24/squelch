// Package auth mints and verifies access tokens, carries the caller in the request context and
// verifies Sign in with Apple / Google identity tokens.
package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const issuer = "squelch-api"

// Claims are the access token claims (IMPLEMENTATION.md WP6: tier, home_feed_id, market, edition).
type Claims struct {
	Tier       string `json:"tier"`
	Product    string `json:"product,omitempty"`
	HomeFeedID string `json:"home_feed_id,omitempty"`
	Market     string `json:"market"`
	Edition    string `json:"edition"`
	jwt.RegisteredClaims
}

// UserID is the token subject.
func (c *Claims) UserID() string { return c.Subject }

// Tokens signs and verifies HS256 access tokens. Keys rotate: tokens are signed with the
// current key (kid "c" + fingerprint) and verified with current or previous.
type Tokens struct {
	keys map[string][]byte
	kid  string
	ttl  time.Duration
	now  func() time.Time
}

func kidFor(key []byte) string {
	// A short non-secret id so rotation does not need key ids in config.
	var h uint32 = 2166136261
	for _, b := range key {
		h = (h ^ uint32(b)) * 16777619
	}
	return fmt.Sprintf("k%08x", h)
}

// NewTokens returns a token service.
func NewTokens(current, previous string, ttl time.Duration) *Tokens {
	t := &Tokens{keys: map[string][]byte{}, ttl: ttl, now: time.Now}
	t.kid = kidFor([]byte(current))
	t.keys[t.kid] = []byte(current)
	if previous != "" {
		t.keys[kidFor([]byte(previous))] = []byte(previous)
	}
	return t
}

// TTL is the access token lifetime.
func (t *Tokens) TTL() time.Duration { return t.ttl }

// Mint signs claims for userID.
func (t *Tokens) Mint(userID string, c Claims) (string, error) {
	now := t.now()
	c.RegisteredClaims = jwt.RegisteredClaims{
		Issuer: issuer, Subject: userID, IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(t.ttl)),
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, c)
	tok.Header["kid"] = t.kid
	return tok.SignedString(t.keys[t.kid])
}

// ErrInvalid means the token is missing, malformed, expired or badly signed.
var ErrInvalid = errors.New("invalid access token")

// Verify parses and validates a token.
func (t *Tokens) Verify(raw string) (*Claims, error) {
	var c Claims
	_, err := jwt.ParseWithClaims(raw, &c, func(tok *jwt.Token) (any, error) {
		kid, _ := tok.Header["kid"].(string)
		if k, ok := t.keys[kid]; ok {
			return k, nil
		}
		return nil, errors.New("unknown key")
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer(issuer), jwt.WithTimeFunc(t.now), jwt.WithExpirationRequired())
	if err != nil || c.Subject == "" {
		return nil, ErrInvalid
	}
	return &c, nil
}

type ctxKey struct{}

// WithClaims stores the caller.
func WithClaims(ctx context.Context, c *Claims) context.Context {
	return context.WithValue(ctx, ctxKey{}, c)
}

// FromContext returns the caller, or nil for unauthenticated requests.
func FromContext(ctx context.Context) *Claims {
	c, _ := ctx.Value(ctxKey{}).(*Claims)
	return c
}

// Bearer extracts a bearer token.
func Bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

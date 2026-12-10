package auth

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Identity is a verified Sign in with Apple / Google account.
type Identity struct {
	Subject string // "apple:<sub>" or "google:<sub>"
	Email   string
}

// Provider verifies one issuer's identity tokens against its JWKS.
type Provider struct {
	Name      string
	Issuers   []string
	JWKSURL   string
	Audiences []string

	client *http.Client
	mu     sync.Mutex
	keys   map[string]*rsa.PublicKey
	until  time.Time
	now    func() time.Time
}

// Apple returns the Sign in with Apple provider.
func Apple(audiences []string) *Provider {
	return &Provider{Name: "apple", Issuers: []string{"https://appleid.apple.com"}, JWKSURL: "https://appleid.apple.com/auth/keys", Audiences: audiences}
}

// Google returns the Google Sign-In provider.
func Google(audiences []string) *Provider {
	return &Provider{Name: "google", Issuers: []string{"https://accounts.google.com", "accounts.google.com"},
		JWKSURL: "https://www.googleapis.com/oauth2/v3/certs", Audiences: audiences}
}

// Verifier tries each configured provider by issuer.
type Verifier struct{ providers []*Provider }

// NewVerifier skips providers without audiences (not configured).
func NewVerifier(ps ...*Provider) *Verifier {
	v := &Verifier{}
	for _, p := range ps {
		if len(p.Audiences) > 0 {
			if p.client == nil {
				p.client = &http.Client{Timeout: 5 * time.Second}
			}
			if p.now == nil {
				p.now = time.Now
			}
			v.providers = append(v.providers, p)
		}
	}
	return v
}

// ErrIdentity means the identity token was rejected.
var ErrIdentity = errors.New("identity token rejected")

// Verify checks signature (RS256), issuer, audience and expiry.
func (v *Verifier) Verify(ctx context.Context, raw string) (Identity, error) {
	var unverified jwt.RegisteredClaims
	if _, _, err := jwt.NewParser().ParseUnverified(raw, &unverified); err != nil {
		return Identity{}, ErrIdentity
	}
	for _, p := range v.providers {
		if !slices.Contains(p.Issuers, unverified.Issuer) {
			continue
		}
		var c struct {
			Email string `json:"email"`
			jwt.RegisteredClaims
		}
		_, err := jwt.ParseWithClaims(raw, &c, func(tok *jwt.Token) (any, error) {
			kid, _ := tok.Header["kid"].(string)
			return p.key(ctx, kid)
		}, jwt.WithValidMethods([]string{"RS256"}), jwt.WithExpirationRequired(), jwt.WithTimeFunc(p.now), jwt.WithLeeway(time.Minute))
		if err != nil || c.Subject == "" || !slices.Contains(p.Issuers, c.Issuer) || !audOK(c.Audience, p.Audiences) {
			return Identity{}, ErrIdentity
		}
		return Identity{Subject: p.Name + ":" + c.Subject, Email: c.Email}, nil
	}
	return Identity{}, ErrIdentity
}

func audOK(got jwt.ClaimStrings, want []string) bool {
	for _, a := range got {
		if slices.Contains(want, a) {
			return true
		}
	}
	return false
}

func (p *Provider) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if k, ok := p.keys[kid]; ok && p.now().Before(p.until) {
		return k, nil
	}
	// Unknown kid or stale cache: refetch (keys rotate).
	keys, err := fetchJWKS(ctx, p.client, p.JWKSURL)
	if err != nil {
		if k, ok := p.keys[kid]; ok {
			return k, nil // keep serving a cached key during a JWKS outage
		}
		return nil, err
	}
	p.keys, p.until = keys, p.now().Add(time.Hour)
	if k, ok := keys[kid]; ok {
		return k, nil
	}
	return nil, fmt.Errorf("%s: unknown key id", p.Name)
}

func fetchJWKS(ctx context.Context, client *http.Client, url string) (map[string]*rsa.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jwks %s: HTTP %d", url, resp.StatusCode)
	}
	var set struct {
		Keys []struct {
			Kty, Kid, N, E string
		} `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&set); err != nil {
		return nil, err
	}
	out := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "RSA" {
			continue
		}
		n, err1 := base64.RawURLEncoding.DecodeString(k.N)
		e, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil || len(e) > 4 {
			continue
		}
		out[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	return out, nil
}

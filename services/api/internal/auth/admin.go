package auth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// Admin roles (docs/BACKEND.md §5).
const (
	RoleAdmin    = "admin"
	RoleReviewer = "reviewer"
)

// Principal is a verified SSO admin or reviewer.
type Principal struct {
	ID      uuid.UUID // UUIDv5(issuer, subject): audit_log.actor_id, review_decision.reviewer_id
	Issuer  string
	Subject string
	Email   string
	Roles   []string
	Dev     bool // the ADMIN_DEV_TOKEN principal
}

// Has reports whether the principal holds role. Admins may also review.
func (p *Principal) Has(role string) bool {
	if p == nil {
		return false
	}
	return slices.Contains(p.Roles, role) || (role == RoleReviewer && slices.Contains(p.Roles, RoleAdmin))
}

// principalNS namespaces principal ids (UUIDv5).
var principalNS = uuid.MustParse("6f1d3c7e-2b8a-5c40-9e11-5a9e0c7d2b31")

// PrincipalID is the stable id of (issuer, subject).
func PrincipalID(issuer, subject string) uuid.UUID {
	return uuid.NewSHA1(principalNS, []byte(issuer+"\x00"+subject))
}

// AdminConfig configures the admin verifier.
type AdminConfig struct {
	Issuer         string   // OIDC issuer (empty: SSO disabled)
	Audience       string   // admin client id
	JWKSURL        string   // empty: discovered from issuer/.well-known/openid-configuration
	RolesClaim     string   // default "roles"; array or space-separated string
	EmailDomain    string   // accepted email domain
	EmailAllowlist []string // accepted emails (either check passing is enough)
	DevToken       string   // static dev token; must be empty in production (config refuses it)
	Production     bool     // refuse the dev token even if set
	Client         *http.Client
	Now            func() time.Time
}

// AdminVerifier verifies admin credentials: an OIDC ID token from the configured issuer with a
// role claim, or (outside production) a static dev token. It is separate from the app's access
// tokens: an app JWT never grants admin rights.
type AdminVerifier struct {
	cfg AdminConfig

	mu      sync.Mutex
	jwksURL string
	p       *Provider
}

// ErrAdmin means the admin credential was rejected.
var ErrAdmin = errors.New("admin credential rejected")

// DevIssuer is the issuer recorded for the dev-token principal.
const DevIssuer = "squelch-dev"

// NewAdminVerifier returns a verifier; Enabled is false when neither SSO nor a dev token is set.
func NewAdminVerifier(c AdminConfig) *AdminVerifier {
	if c.RolesClaim == "" {
		c.RolesClaim = "roles"
	}
	if c.Client == nil {
		c.Client = &http.Client{Timeout: 5 * time.Second}
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	c.Issuer = strings.TrimRight(c.Issuer, "/")
	return &AdminVerifier{cfg: c, jwksURL: c.JWKSURL}
}

// Enabled reports whether any admin credential can be accepted.
func (v *AdminVerifier) Enabled() bool {
	return v != nil && (v.cfg.Issuer != "" || v.devAllowed())
}

func (v *AdminVerifier) devAllowed() bool { return v.cfg.DevToken != "" && !v.cfg.Production }

// Verify checks a bearer credential.
func (v *AdminVerifier) Verify(ctx context.Context, raw string) (*Principal, error) {
	if v == nil || raw == "" {
		return nil, ErrAdmin
	}
	if v.devAllowed() && len(raw) == len(v.cfg.DevToken) && subtle.ConstantTimeCompare([]byte(raw), []byte(v.cfg.DevToken)) == 1 {
		return &Principal{ID: PrincipalID(DevIssuer, "dev-admin"), Issuer: DevIssuer, Subject: "dev-admin",
			Email: "dev-admin@localhost", Roles: []string{RoleAdmin, RoleReviewer}, Dev: true}, nil
	}
	if v.cfg.Issuer == "" {
		return nil, ErrAdmin
	}
	p, err := v.provider(ctx)
	if err != nil {
		return nil, err
	}
	claims := jwt.MapClaims{}
	_, err = jwt.ParseWithClaims(raw, claims, func(tok *jwt.Token) (any, error) {
		kid, _ := tok.Header["kid"].(string)
		return p.key(ctx, kid)
	}, jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(v.cfg.Issuer), jwt.WithAudience(v.cfg.Audience),
		jwt.WithExpirationRequired(), jwt.WithTimeFunc(v.cfg.Now), jwt.WithLeeway(30*time.Second))
	if err != nil {
		return nil, ErrAdmin
	}
	sub, _ := claims["sub"].(string)
	email, _ := claims["email"].(string)
	if sub == "" || !v.emailOK(email, claims["email_verified"]) {
		return nil, ErrAdmin
	}
	roles := filterRoles(claimStrings(claims[v.cfg.RolesClaim]))
	if len(roles) == 0 {
		return nil, ErrAdmin
	}
	return &Principal{ID: PrincipalID(v.cfg.Issuer, sub), Issuer: v.cfg.Issuer, Subject: sub, Email: strings.ToLower(email), Roles: roles}, nil
}

func (v *AdminVerifier) emailOK(email string, verified any) bool {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return false
	}
	if b, ok := verified.(bool); ok && !b {
		return false
	}
	for _, a := range v.cfg.EmailAllowlist {
		if strings.EqualFold(strings.TrimSpace(a), email) {
			return true
		}
	}
	if d := v.cfg.EmailDomain; d != "" {
		return strings.HasSuffix(email, "@"+strings.ToLower(d))
	}
	return false
}

// claimStrings reads an array claim or a space-separated string claim.
func claimStrings(v any) []string {
	switch t := v.(type) {
	case string:
		return strings.Fields(t)
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func filterRoles(in []string) []string {
	var out []string
	for _, r := range in {
		r = strings.ToLower(strings.TrimSpace(r))
		if (r == RoleAdmin || r == RoleReviewer) && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	slices.Sort(out)
	return out
}

// provider returns the JWKS-backed key source, discovering the JWKS URL once.
func (v *AdminVerifier) provider(ctx context.Context) (*Provider, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.p != nil {
		return v.p, nil
	}
	if v.jwksURL == "" {
		u, err := discoverJWKS(ctx, v.cfg.Client, v.cfg.Issuer)
		if err != nil {
			return nil, fmt.Errorf("admin oidc discovery: %w", err)
		}
		v.jwksURL = u
	}
	v.p = &Provider{Name: "admin", Issuers: []string{v.cfg.Issuer}, JWKSURL: v.jwksURL, Audiences: []string{v.cfg.Audience},
		client: v.cfg.Client, now: v.cfg.Now}
	return v.p, nil
}

func discoverJWKS(ctx context.Context, client *http.Client, issuer string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, issuer+"/.well-known/openid-configuration", nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var doc struct {
		Issuer  string `json:"issuer"`
		JWKSURI string `json:"jwks_uri"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return "", err
	}
	if strings.TrimRight(doc.Issuer, "/") != issuer || doc.JWKSURI == "" {
		return "", errors.New("discovery document does not match the issuer")
	}
	return doc.JWKSURI, nil
}

type principalKey struct{}

// WithPrincipal stores the admin caller.
func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFrom returns the admin caller or nil.
func PrincipalFrom(ctx context.Context) *Principal {
	p, _ := ctx.Value(principalKey{}).(*Principal)
	return p
}

package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const devTok = "dev-admin-token-0123456789abcdef-xyz"

func TestAdminDevToken(t *testing.T) {
	ctx := context.Background()
	v := NewAdminVerifier(AdminConfig{DevToken: devTok})
	p, err := v.Verify(ctx, devTok)
	if err != nil || !p.Dev || !p.Has(RoleAdmin) || !p.Has(RoleReviewer) {
		t.Fatalf("dev token: %+v %v", p, err)
	}
	if p.ID != PrincipalID(DevIssuer, "dev-admin") {
		t.Fatal("principal id must be stable")
	}
	if _, err := v.Verify(ctx, devTok+"x"); err == nil {
		t.Fatal("wrong token accepted")
	}
	prod := NewAdminVerifier(AdminConfig{DevToken: devTok, Production: true})
	if _, err := prod.Verify(ctx, devTok); err == nil {
		t.Fatal("production must refuse the dev token")
	}
	if prod.Enabled() {
		t.Fatal("production with only a dev token has no admin sign-in")
	}
}

type oidcTestIssuer struct {
	srv *httptest.Server
	key *rsa.PrivateKey
}

func newOIDCTestIssuer(t *testing.T) *oidcTestIssuer {
	t.Helper()
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	o := &oidcTestIssuer{key: key}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": o.srv.URL, "jwks_uri": o.srv.URL + "/jwks"})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kty": "RSA", "kid": "k1",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())}}})
	})
	o.srv = httptest.NewServer(mux)
	t.Cleanup(o.srv.Close)
	return o
}

func (o *oidcTestIssuer) sign(t *testing.T, claims jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = "k1"
	s, err := tok.SignedString(o.key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestAdminOIDC(t *testing.T) {
	o := newOIDCTestIssuer(t)
	v := NewAdminVerifier(AdminConfig{Issuer: o.srv.URL, Audience: "squelch-admin", EmailDomain: "squelch.example",
		EmailAllowlist: []string{"contractor@else.example"}, Client: o.srv.Client()})
	ctx := context.Background()
	base := func(mut func(jwt.MapClaims)) string {
		c := jwt.MapClaims{"iss": o.srv.URL, "aud": "squelch-admin", "sub": "u1", "email": "Ana@Squelch.example",
			"email_verified": true, "roles": []string{"reviewer"}, "exp": time.Now().Add(time.Hour).Unix()}
		if mut != nil {
			mut(c)
		}
		return o.sign(t, c)
	}
	p, err := v.Verify(ctx, base(nil))
	if err != nil || !p.Has(RoleReviewer) || p.Has(RoleAdmin) || p.Email != "ana@squelch.example" {
		t.Fatalf("reviewer: %+v %v", p, err)
	}
	if p, err := v.Verify(ctx, base(func(c jwt.MapClaims) { c["roles"] = "admin other" })); err != nil || !p.Has(RoleAdmin) || !p.Has(RoleReviewer) {
		t.Fatalf("admin implies reviewer: %+v %v", p, err)
	}
	if _, err := v.Verify(ctx, base(func(c jwt.MapClaims) { c["email"] = "contractor@else.example" })); err != nil {
		t.Fatalf("allowlisted email: %v", err)
	}
	for name, mut := range map[string]func(jwt.MapClaims){
		"no role":        func(c jwt.MapClaims) { c["roles"] = []string{"viewer"} },
		"other domain":   func(c jwt.MapClaims) { c["email"] = "x@evil.example" },
		"lookalike":      func(c jwt.MapClaims) { c["email"] = "x@evilsquelch.example" },
		"unverified":     func(c jwt.MapClaims) { c["email_verified"] = false },
		"wrong audience": func(c jwt.MapClaims) { c["aud"] = "app" },
		"wrong issuer":   func(c jwt.MapClaims) { c["iss"] = "https://other.example" },
		"expired":        func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Hour).Unix() },
		"no expiry":      func(c jwt.MapClaims) { delete(c, "exp") },
		"no subject":     func(c jwt.MapClaims) { delete(c, "sub") },
	} {
		if _, err := v.Verify(ctx, base(mut)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// HS256 with the public modulus as secret (alg confusion) is refused.
	hs := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"iss": o.srv.URL, "aud": "squelch-admin", "sub": "u1",
		"email": "a@squelch.example", "roles": "admin", "exp": time.Now().Add(time.Hour).Unix()})
	hs.Header["kid"] = "k1"
	raw, _ := hs.SignedString(o.key.N.Bytes())
	if _, err := v.Verify(ctx, raw); err == nil || strings.Contains(raw, "none") {
		t.Fatal("HS256 accepted")
	}
}

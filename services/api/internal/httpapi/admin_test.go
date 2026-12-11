package httpapi

import (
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

	"github.com/squelch/squelch/services/api/internal/auth"
	"github.com/squelch/squelch/services/api/internal/store"
)

// testIssuer is a minimal OIDC issuer for admin tokens.
type testIssuer struct {
	srv *httptest.Server
	key *rsa.PrivateKey
}

func newTestIssuer(t *testing.T) *testIssuer {
	t.Helper()
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	ti := &testIssuer{key: key}
	ti.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kty": "RSA", "kid": "k1",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())}}})
	}))
	t.Cleanup(ti.srv.Close)
	return ti
}

func (ti *testIssuer) verifier(dev string) *auth.AdminVerifier {
	return auth.NewAdminVerifier(auth.AdminConfig{Issuer: "https://sso.squelch.example", Audience: "squelch-admin",
		JWKSURL: ti.srv.URL, EmailDomain: "squelch.example", DevToken: dev, Client: ti.srv.Client()})
}

func (ti *testIssuer) token(t *testing.T, sub string, roles ...string) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": "https://sso.squelch.example", "aud": "squelch-admin",
		"sub": sub, "email": sub + "@squelch.example", "roles": roles, "exp": time.Now().Add(time.Hour).Unix()})
	tok.Header["kid"] = "k1"
	s, err := tok.SignedString(ti.key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Refusals happen before any database access, so no store is needed here.
func TestAdminAuthRefusals(t *testing.T) {
	ti := newTestIssuer(t)
	s := New(Deps{Admin: ti.verifier(""), Tokens: auth.NewTokens(strings.Repeat("j", 32), "", time.Minute)})
	h := s.Handler()
	appTok, _ := auth.NewTokens(strings.Repeat("j", 32), "", time.Minute).Mint("user-1", auth.Claims{})
	cases := []struct {
		name, method, path, token string
		want                      int
	}{
		{"no token", "GET", "/v1/admin/review", "", 401},
		{"app session token is not an admin token", "GET", "/v1/admin/review", appTok, 401},
		{"garbage", "GET", "/v1/admin/flags", "nope", 401},
		{"reviewer cannot list flags", "GET", "/v1/admin/flags", ti.token(t, "rev", "reviewer"), 403},
		{"reviewer cannot kill feeds", "POST", "/v1/admin/kill-switch", ti.token(t, "rev", "reviewer"), 403},
		{"reviewer cannot flip legal status", "PUT", "/v1/admin/feeds/0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b/legal-status", ti.token(t, "rev", "reviewer"), 403},
	}
	for _, c := range cases {
		req := httptest.NewRequest(c.method, c.path, strings.NewReader(`{}`))
		if c.token != "" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("%s: %d want %d (%s)", c.name, rec.Code, c.want, rec.Body.String())
		}
	}
	// Admin disabled entirely: everything is 401.
	off := New(Deps{Tokens: auth.NewTokens(strings.Repeat("j", 32), "", time.Minute)}).Handler()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/v1/admin/review", nil)
	req.Header.Set("Authorization", "Bearer "+ti.token(t, "adm", "admin"))
	off.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("admin not configured: %d", rec.Code)
	}
}

func TestFreeAlertsRule(t *testing.T) {
	if !freeAlertsOK(nil) {
		t.Fatal("no subscriptions is fine")
	}
	ok := []struct {
		kind, sev string
		banter    bool
		n         int
		want      bool
	}{
		{"airport", "high", false, 1, true},
		{"airport", "medium", false, 1, false},
		{"airport", "high", true, 1, false},
		{"feed", "high", false, 1, false},
		{"airport", "high", false, 2, false},
	}
	for _, c := range ok {
		var subs []store.AlertSub
		for i := 0; i < c.n; i++ {
			subs = append(subs, store.AlertSub{ScopeKind: c.kind, ScopeValue: "KSFO", MinSeverity: c.sev, IncludeBanter: c.banter})
		}
		if got := freeAlertsOK(subs); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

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
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const k1 = "0123456789abcdef0123456789abcdef-one"
const k2 = "0123456789abcdef0123456789abcdef-two"

func TestTokensMintVerifyRotate(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	old := NewTokens(k1, "", 15*time.Minute)
	old.now = func() time.Time { return now }
	raw, err := old.Mint("user-1", Claims{Tier: "free", Market: "US", Edition: "US"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := old.Verify(raw)
	if err != nil || c.UserID() != "user-1" || c.Tier != "free" || c.ExpiresAt.Sub(now) != 15*time.Minute {
		t.Fatalf("verify: %+v %v", c, err)
	}
	// Rotation: the new current key still accepts tokens signed with the previous one.
	rotated := NewTokens(k2, k1, 15*time.Minute)
	rotated.now = old.now
	if _, err := rotated.Verify(raw); err != nil {
		t.Fatalf("previous key not accepted: %v", err)
	}
	if _, err := NewTokens(k2, "", time.Minute).Verify(raw); err == nil {
		t.Fatal("unknown key accepted")
	}
	old.now = func() time.Time { return now.Add(16 * time.Minute) }
	if _, err := old.Verify(raw); err == nil {
		t.Fatal("expired token accepted")
	}
	// alg=none and tampering are rejected.
	none := jwt.NewWithClaims(jwt.SigningMethodNone, Claims{Tier: "premium", RegisteredClaims: jwt.RegisteredClaims{Subject: "x", Issuer: issuer,
		ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour))}})
	s, _ := none.SignedString(jwt.UnsafeAllowNoneSignatureType)
	if _, err := rotated.Verify(s); err == nil {
		t.Fatal("alg none accepted")
	}
}

func TestIdentityVerifier(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	jwks := map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "kid": "kid1", "n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}}}
	fetches := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fetches++; _ = json.NewEncoder(w).Encode(jwks) }))
	defer srv.Close()
	p := Apple([]string{"com.squelch.app"})
	p.JWKSURL = srv.URL
	v := NewVerifier(p, Google(nil))

	sign := func(iss, aud, kid string, exp time.Time) string {
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": iss, "aud": aud, "sub": "000123.abc", "email": "a@b.example", "exp": exp.Unix()})
		tok.Header["kid"] = kid
		s, err := tok.SignedString(key)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	ctx := context.Background()
	id, err := v.Verify(ctx, sign("https://appleid.apple.com", "com.squelch.app", "kid1", time.Now().Add(time.Hour)))
	if err != nil || id.Subject != "apple:000123.abc" || id.Email != "a@b.example" {
		t.Fatalf("valid token: %+v %v", id, err)
	}
	for name, tok := range map[string]string{
		"wrong audience":        sign("https://appleid.apple.com", "com.other", "kid1", time.Now().Add(time.Hour)),
		"expired":               sign("https://appleid.apple.com", "com.squelch.app", "kid1", time.Now().Add(-time.Hour)),
		"unknown kid":           sign("https://appleid.apple.com", "com.squelch.app", "kid2", time.Now().Add(time.Hour)),
		"google not configured": sign("https://accounts.google.com", "com.squelch.app", "kid1", time.Now().Add(time.Hour)),
		"garbage":               "not-a-jwt",
	} {
		if _, err := v.Verify(ctx, tok); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if fetches > 3 {
		t.Fatalf("JWKS fetched %d times; the cache should hold known keys", fetches)
	}
}

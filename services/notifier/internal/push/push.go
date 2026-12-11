// Package push delivers notifications to devices: APNs (HTTP/2, token-based ES256 auth), FCM
// HTTP v1 (OAuth2 service-account JWT) and a dry-run logger for local development. Everything
// is the standard library; JWTs are signed here (ES256 for APNs, RS256 for Google OAuth).
package push

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"strconv"
	"time"
)

// Message is one notification, identical for every device of a user.
type Message struct {
	ID       string // event id or scheduled_push id (also the APNs collapse id)
	Kind     string // event | trial_reminder
	Severity string // high => time-sensitive / high priority
	Title    string
	Body     string
	DeepLink string
	TTL      time.Duration // how long the provider may hold it for an offline device
}

// Outcome of one device send (push_sent_total{result}).
type Outcome string

const (
	Sent           Outcome = "sent"
	DryRun         Outcome = "dry_run"
	InvalidToken   Outcome = "invalid_token"   // delete the push_token
	RetryExhausted Outcome = "retry_exhausted" // 429/5xx after every attempt
	Failed         Outcome = "error"           // permanent provider error or transport failure
)

// Provider sends to one platform.
type Provider interface {
	Send(ctx context.Context, token string, m Message) (Outcome, error)
}

// Retry policy for 429 and 5xx: 4 attempts, exponential backoff from 250 ms, Retry-After honoured
// up to 30 s.
var (
	Attempts      = 4
	BaseBackoff   = 250 * time.Millisecond
	MaxRetryAfter = 30 * time.Second
)

// errRetry marks a retryable response; after carries Retry-After when the provider sent one.
type errRetry struct {
	status int
	after  time.Duration
}

func (e *errRetry) Error() string { return fmt.Sprintf("retryable status %d", e.status) }

// withRetry runs try until it returns something other than *errRetry or attempts run out.
func withRetry(ctx context.Context, try func() (Outcome, error)) (Outcome, error) {
	var last error
	for i := 0; i < Attempts; i++ {
		out, err := try()
		var r *errRetry
		if !errors.As(err, &r) {
			return out, err
		}
		last = err
		if i == Attempts-1 {
			break
		}
		wait := BaseBackoff << i
		if r.after > 0 {
			wait = min(r.after, MaxRetryAfter)
		}
		select {
		case <-ctx.Done():
			return Failed, ctx.Err()
		case <-time.After(wait):
		}
	}
	return RetryExhausted, last
}

func retryAfter(h http.Header) time.Duration {
	v := h.Get("Retry-After")
	if v == "" {
		return 0
	}
	if s, err := strconv.Atoi(v); err == nil && s >= 0 {
		return time.Duration(s) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		return max(0, time.Until(t))
	}
	return 0
}

func retryable(status int) bool { return status == http.StatusTooManyRequests || status >= 500 }

// ---------- JWT ----------

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func signingInput(header, claims any) (string, error) {
	h, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	c, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	return b64(h) + "." + b64(c), nil
}

// SignES256 builds a compact JWS with ES256 (signature is r||s, 32 bytes each).
func SignES256(key *ecdsa.PrivateKey, header, claims any) (string, error) {
	in, err := signingInput(header, claims)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(in))
	r, s, err := ecdsa.Sign(rand.Reader, key, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return in + "." + b64(sig), nil
}

// VerifyES256 checks a compact ES256 JWS (used by tests and the local APNs stub).
func VerifyES256(pub *ecdsa.PublicKey, token string) bool {
	in, sig, ok := cutLast(token)
	if !ok {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || len(raw) != 64 {
		return false
	}
	sum := sha256.Sum256([]byte(in))
	return ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(raw[:32]), new(big.Int).SetBytes(raw[32:]))
}

// SignRS256 builds a compact JWS with RS256.
func SignRS256(key *rsa.PrivateKey, header, claims any) (string, error) {
	in, err := signingInput(header, claims)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(in))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return in + "." + b64(sig), nil
}

func cutLast(token string) (string, string, bool) {
	for i := len(token) - 1; i >= 0; i-- {
		if token[i] == '.' {
			return token[:i], token[i+1:], true
		}
	}
	return "", "", false
}

func parsePKCS8(pemBytes []byte) (any, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("no PEM block")
	}
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	if k, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	return x509.ParsePKCS1PrivateKey(block.Bytes)
}

// ---------- dry run ----------

// Logger is the dry-run provider: it logs what would be sent (no token, no user id).
type Logger struct {
	Platform string
	Log      *slog.Logger
}

// Send logs and reports DryRun.
func (l *Logger) Send(_ context.Context, token string, m Message) (Outcome, error) {
	sum := sha256.Sum256([]byte(token))
	l.Log.Info("push dry run", "platform", l.Platform, "token_hash", fmt.Sprintf("%x", sum[:4]),
		"kind", m.Kind, "id", m.ID, "severity", m.Severity, "title", m.Title, "deep_link", m.DeepLink)
	return DryRun, nil
}

// HTTPClient is the shared client for providers: HTTP/2 over TLS 1.2+.
func HTTPClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ForceAttemptHTTP2 = true
	tr.MaxIdleConnsPerHost = 16
	return &http.Client{Transport: tr, Timeout: 15 * time.Second}
}

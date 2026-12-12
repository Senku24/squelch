package push

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// APNs sends through Apple's HTTP/2 provider API with token-based authentication.
type APNs struct {
	base   string // https://api.push.apple.com or https://api.sandbox.push.apple.com
	topic  string // bundle id
	keyID  string
	teamID string
	key    *ecdsa.PrivateKey
	hc     *http.Client
	now    func() time.Time

	mu    sync.Mutex
	jwt   string
	jwtAt time.Time
}

// APNs provider tokens are valid for an hour and must not be refreshed more than every 20
// minutes; refresh at 50.
const apnsTokenTTL = 50 * time.Minute

// NewAPNs parses the .p8 key (PKCS#8 PEM, P-256).
func NewAPNs(base, topic, keyID, teamID string, p8 []byte, hc *http.Client) (*APNs, error) {
	k, err := parsePKCS8(p8)
	if err != nil {
		return nil, fmt.Errorf("APNS_KEY: %w", err)
	}
	ec, ok := k.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("APNS_KEY: not an EC (P-256) key")
	}
	if hc == nil {
		hc = HTTPClient()
	}
	return &APNs{base: base, topic: topic, keyID: keyID, teamID: teamID, key: ec, hc: hc, now: time.Now}, nil
}

func (a *APNs) token(force bool) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	if !force && a.jwt != "" && now.Sub(a.jwtAt) < apnsTokenTTL {
		return a.jwt, nil
	}
	t, err := SignES256(a.key, map[string]string{"alg": "ES256", "kid": a.keyID},
		map[string]any{"iss": a.teamID, "iat": now.Unix()})
	if err != nil {
		return "", err
	}
	a.jwt, a.jwtAt = t, now
	return t, nil
}

type apnsAlert struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

type apnsAps struct {
	Alert             apnsAlert `json:"alert"`
	Sound             string    `json:"sound,omitempty"`
	ThreadID          string    `json:"thread-id,omitempty"`
	InterruptionLevel string    `json:"interruption-level,omitempty"`
}

type apnsPayload struct {
	Aps      apnsAps `json:"aps"`
	DeepLink string  `json:"deep_link"`
	ID       string  `json:"id"`
	Kind     string  `json:"kind"`
}

// APNsPayload is the JSON body sent for m (exported for tests).
func APNsPayload(m Message) ([]byte, error) {
	level := "active"
	if m.Severity == "high" {
		level = "time-sensitive"
	}
	return json.Marshal(apnsPayload{
		Aps:      apnsAps{Alert: apnsAlert{Title: m.Title, Body: m.Body}, Sound: "default", ThreadID: m.Kind, InterruptionLevel: level},
		DeepLink: m.DeepLink, ID: m.ID, Kind: m.Kind,
	})
}

// Send delivers to one device token.
func (a *APNs) Send(ctx context.Context, token string, m Message) (Outcome, error) {
	body, err := APNsPayload(m)
	if err != nil {
		return Failed, err
	}
	refreshed := false
	return withRetry(ctx, func() (Outcome, error) {
		jwt, err := a.token(false)
		if err != nil {
			return Failed, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.base+"/3/device/"+url.PathEscape(token), bytes.NewReader(body))
		if err != nil {
			return Failed, err
		}
		req.Header.Set("authorization", "bearer "+jwt)
		req.Header.Set("apns-topic", a.topic)
		req.Header.Set("apns-push-type", "alert")
		req.Header.Set("apns-priority", "10")
		if m.TTL > 0 {
			req.Header.Set("apns-expiration", fmt.Sprint(a.now().Add(m.TTL).Unix()))
		}
		if m.ID != "" && len(m.ID) <= 64 {
			req.Header.Set("apns-collapse-id", m.ID)
		}
		req.Header.Set("content-type", "application/json")
		resp, err := a.hc.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return Failed, ctx.Err()
			}
			return Failed, &errRetry{status: 0} // transport error: retry
		}
		defer resp.Body.Close()
		var r struct {
			Reason string `json:"reason"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&r)
		switch {
		case resp.StatusCode == http.StatusOK:
			return Sent, nil
		case resp.StatusCode == http.StatusGone,
			resp.StatusCode == http.StatusBadRequest && (r.Reason == "BadDeviceToken" || r.Reason == "DeviceTokenNotForTopic"):
			return InvalidToken, fmt.Errorf("apns %d %s", resp.StatusCode, r.Reason)
		case resp.StatusCode == http.StatusForbidden && (r.Reason == "ExpiredProviderToken" || r.Reason == "InvalidProviderToken") && !refreshed:
			refreshed = true
			if _, err := a.token(true); err != nil {
				return Failed, err
			}
			return Failed, &errRetry{status: resp.StatusCode}
		case retryable(resp.StatusCode):
			return Failed, &errRetry{status: resp.StatusCode, after: retryAfter(resp.Header)}
		}
		return Failed, fmt.Errorf("apns %d %s", resp.StatusCode, r.Reason)
	})
}

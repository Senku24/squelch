package push

import (
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const fcmScope = "https://www.googleapis.com/auth/firebase.messaging"

// FCM sends through Firebase Cloud Messaging HTTP v1 with a service-account OAuth2 token.
type FCM struct {
	base     string // https://fcm.googleapis.com
	tokenURL string
	project  string
	email    string
	key      *rsa.PrivateKey
	hc       *http.Client
	now      func() time.Time

	mu     sync.Mutex
	access string
	exp    time.Time
}

type serviceAccount struct {
	ProjectID   string `json:"project_id"`
	PrivateKey  string `json:"private_key"`
	ClientEmail string `json:"client_email"`
	TokenURI    string `json:"token_uri"`
}

// NewFCM parses the service account JSON. tokenURL overrides its token_uri when set.
func NewFCM(base, tokenURL string, saJSON []byte, hc *http.Client) (*FCM, error) {
	var sa serviceAccount
	if err := json.Unmarshal(saJSON, &sa); err != nil {
		return nil, fmt.Errorf("FCM_SERVICE_ACCOUNT: %w", err)
	}
	if sa.ProjectID == "" || sa.ClientEmail == "" || sa.PrivateKey == "" {
		return nil, errors.New("FCM_SERVICE_ACCOUNT: project_id, client_email and private_key are required")
	}
	k, err := parsePKCS8([]byte(sa.PrivateKey))
	if err != nil {
		return nil, fmt.Errorf("FCM_SERVICE_ACCOUNT private_key: %w", err)
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("FCM_SERVICE_ACCOUNT private_key: not an RSA key")
	}
	if tokenURL == "" {
		tokenURL = sa.TokenURI
	}
	if tokenURL == "" {
		tokenURL = "https://oauth2.googleapis.com/token"
	}
	if hc == nil {
		hc = HTTPClient()
	}
	return &FCM{base: base, tokenURL: tokenURL, project: sa.ProjectID, email: sa.ClientEmail, key: rk, hc: hc, now: time.Now}, nil
}

// accessToken returns a cached OAuth2 access token, refreshing 5 minutes before expiry.
func (f *FCM) accessToken(ctx context.Context, force bool) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()
	if !force && f.access != "" && now.Before(f.exp.Add(-5*time.Minute)) {
		return f.access, nil
	}
	assertion, err := SignRS256(f.key, map[string]string{"alg": "RS256", "typ": "JWT"}, map[string]any{
		"iss": f.email, "scope": fcmScope, "aud": f.tokenURL, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	})
	if err != nil {
		return "", err
	}
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {assertion}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := f.hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var tr struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&tr); err != nil || resp.StatusCode != http.StatusOK || tr.AccessToken == "" {
		return "", fmt.Errorf("fcm oauth token: status %d", resp.StatusCode)
	}
	if tr.ExpiresIn <= 0 {
		tr.ExpiresIn = 3600
	}
	f.access, f.exp = tr.AccessToken, now.Add(time.Duration(tr.ExpiresIn)*time.Second)
	return f.access, nil
}

// FCMMessage is the HTTP v1 request body for m (exported for tests).
func FCMMessage(token string, m Message) ([]byte, error) {
	priority, channel := "NORMAL", "alerts"
	if m.Severity == "high" {
		priority = "HIGH"
	}
	if m.Kind == "trial_reminder" {
		channel = "account"
	}
	ttl := m.TTL
	if ttl <= 0 {
		ttl = time.Hour
	}
	return json.Marshal(map[string]any{"message": map[string]any{
		"token":        token,
		"notification": map[string]string{"title": m.Title, "body": m.Body},
		"data":         map[string]string{"deep_link": m.DeepLink, "id": m.ID, "kind": m.Kind},
		"android": map[string]any{
			"priority":     priority,
			"ttl":          fmt.Sprintf("%ds", int(ttl.Seconds())),
			"collapse_key": m.ID,
			"notification": map[string]string{"channel_id": channel},
		},
	}})
}

type fcmError struct {
	Error struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
		Details []struct {
			Type      string `json:"@type"`
			ErrorCode string `json:"errorCode"`
		} `json:"details"`
	} `json:"error"`
}

func (e *fcmError) code() string {
	for _, d := range e.Error.Details {
		if d.ErrorCode != "" {
			return d.ErrorCode
		}
	}
	return e.Error.Status
}

// Send delivers to one registration token.
func (f *FCM) Send(ctx context.Context, token string, m Message) (Outcome, error) {
	body, err := FCMMessage(token, m)
	if err != nil {
		return Failed, err
	}
	refreshed := false
	return withRetry(ctx, func() (Outcome, error) {
		at, err := f.accessToken(ctx, false)
		if err != nil {
			if ctx.Err() != nil {
				return Failed, ctx.Err()
			}
			return Failed, &errRetry{status: 0}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.base+"/v1/projects/"+url.PathEscape(f.project)+"/messages:send", bytes.NewReader(body))
		if err != nil {
			return Failed, err
		}
		req.Header.Set("Authorization", "Bearer "+at)
		req.Header.Set("Content-Type", "application/json")
		resp, err := f.hc.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return Failed, ctx.Err()
			}
			return Failed, &errRetry{status: 0}
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			return Sent, nil
		}
		var fe fcmError
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&fe)
		code := fe.code()
		switch {
		case code == "UNREGISTERED" || resp.StatusCode == http.StatusNotFound,
			resp.StatusCode == http.StatusBadRequest && code == "INVALID_ARGUMENT" && strings.Contains(strings.ToLower(fe.Error.Message), "registration token"):
			return InvalidToken, fmt.Errorf("fcm %d %s", resp.StatusCode, code)
		case resp.StatusCode == http.StatusUnauthorized && !refreshed:
			refreshed = true
			if _, err := f.accessToken(ctx, true); err != nil {
				return Failed, err
			}
			return Failed, &errRetry{status: resp.StatusCode}
		case retryable(resp.StatusCode):
			return Failed, &errRetry{status: resp.StatusCode, after: retryAfter(resp.Header)}
		}
		return Failed, fmt.Errorf("fcm %d %s", resp.StatusCode, code)
	})
}

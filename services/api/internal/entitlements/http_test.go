package entitlements

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// These run without a database: every path rejects before touching the pool.
func TestWebhookRejects(t *testing.T) {
	s := New(nil, Config{WebhookSecret: "s3cret"}, nil)
	h := s.WebhookHandler()
	valid := `{"api_version":"1.0","event":{"id":"e1","type":"TEST"}}`
	cases := []struct {
		name, method, auth, body string
		want                     int
	}{
		{"get", http.MethodGet, "Bearer s3cret", valid, http.StatusMethodNotAllowed},
		{"no auth", http.MethodPost, "", valid, http.StatusUnauthorized},
		{"wrong secret", http.MethodPost, "Bearer nope", valid, http.StatusUnauthorized},
		{"no bearer prefix", http.MethodPost, "s3cret", valid, http.StatusUnauthorized},
		{"malformed", http.MethodPost, "Bearer s3cret", `{"event":`, http.StatusBadRequest},
		{"no id", http.MethodPost, "Bearer s3cret", `{"event":{"type":"TEST"}}`, http.StatusBadRequest},
		{"no type", http.MethodPost, "Bearer s3cret", `{"event":{"id":"x"}}`, http.StatusBadRequest},
		{"too big", http.MethodPost, "Bearer s3cret", `{"event":{"id":"x","type":"TEST","pad":"` + strings.Repeat("a", maxWebhookBody) + `"}}`, http.StatusBadRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest(c.method, "/v1/webhooks/revenuecat", strings.NewReader(c.body))
			if c.auth != "" {
				r.Header.Set("Authorization", c.auth)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != c.want {
				t.Fatalf("status %d, want %d: %s", w.Code, c.want, w.Body)
			}
		})
	}
}

func TestWebhookFailsClosedWithoutSecret(t *testing.T) {
	h := New(nil, Config{}, nil).WebhookHandler()
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{}`))
	r.Header.Set("Authorization", "Bearer ")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status %d", w.Code)
	}
}

func TestFetchSubscriber(t *testing.T) {
	var gotPath, gotAuth string
	status, retryAfter := http.StatusOK, ""
	body := `{"subscriber":{"original_app_user_id":"$RCAnonymousID:a b","subscriptions":{"squelch_annual":{"expires_date":"2027-01-01T00:00:00Z","period_type":"normal","store":"app_store"}},"non_subscriptions":{}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.EscapedPath(), r.Header.Get("Authorization")
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	s := New(nil, Config{APIKey: "sk_test", APIBase: srv.URL + "/"}, nil)
	ctx := context.Background()

	resp, err := s.fetchSubscriber(ctx, "$RCAnonymousID:a b")
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer sk_test" {
		t.Fatalf("auth %q", gotAuth)
	}
	if gotPath != "/v1/subscribers/$RCAnonymousID:a%20b" {
		t.Fatalf("path %q", gotPath)
	}
	sub := resp.Subscriber.Subscriptions["squelch_annual"]
	if sub.ExpiresDate == nil || !sub.ExpiresDate.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("parsed %+v", sub)
	}

	status = http.StatusNotFound
	resp, err = s.fetchSubscriber(ctx, "x")
	if err != nil || len(resp.Subscriber.Subscriptions) != 0 {
		t.Fatalf("404 should be no purchases: %v %+v", err, resp)
	}

	status, retryAfter = http.StatusTooManyRequests, "7"
	_, err = s.fetchSubscriber(ctx, "x")
	var ue *upstreamError
	if !errors.Is(err, errRetryLater) || !errors.As(err, &ue) || ue.RetryAfter != 7*time.Second {
		t.Fatalf("429: %v", err)
	}

	status, retryAfter = http.StatusBadGateway, ""
	if _, err = s.fetchSubscriber(ctx, "x"); !errors.Is(err, errRetryLater) {
		t.Fatalf("502 should be retryable: %v", err)
	}

	status = http.StatusUnauthorized
	if _, err = s.fetchSubscriber(ctx, "x"); err == nil || errors.Is(err, errRetryLater) {
		t.Fatalf("401 should be a hard error: %v", err)
	}
}

func TestReconcileDisabledWithoutKey(t *testing.T) {
	s := New(nil, Config{}, nil)
	if err := s.ReconcileUser(context.Background(), "0193b0f4-2222-7a10-9a2b-3c4d5e6f7a8b"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	s.RunReconcile(ctx) // returns when ctx is done
}

package push

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func init() { BaseBackoff = time.Millisecond }

var msg = Message{ID: "0193b0f3-1111-7a10-9a2b-3c4d5e6f7a8b", Kind: "event", Severity: "high",
	Title: "Bird strike on departure", Body: "UAL 2209 is returning. Tap to listen.", DeepLink: "squelch://event/x", TTL: time.Hour}

func ecKey(t *testing.T) (*ecdsa.PrivateKey, []byte) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	return k, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

func TestAPNs(t *testing.T) {
	key, p8 := ecKey(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		auth := strings.TrimPrefix(r.Header.Get("authorization"), "bearer ")
		if !VerifyES256(&key.PublicKey, auth) {
			w.WriteHeader(403)
			_, _ = io.WriteString(w, `{"reason":"InvalidProviderToken"}`)
			return
		}
		if r.Header.Get("apns-topic") != "com.example.squelch" || r.Header.Get("apns-push-type") != "alert" {
			t.Errorf("headers %v", r.Header)
		}
		var p map[string]any
		_ = json.NewDecoder(r.Body).Decode(&p)
		aps := p["aps"].(map[string]any)
		if aps["interruption-level"] != "time-sensitive" || p["deep_link"] != "squelch://event/x" {
			t.Errorf("payload %v", p)
		}
		switch strings.TrimPrefix(r.URL.Path, "/3/device/") {
		case "good":
			w.WriteHeader(200)
		case "gone":
			w.WriteHeader(410)
			_, _ = io.WriteString(w, `{"reason":"Unregistered"}`)
		case "bad":
			w.WriteHeader(400)
			_, _ = io.WriteString(w, `{"reason":"BadDeviceToken"}`)
		case "flaky":
			if n%2 == 1 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(429)
				return
			}
			w.WriteHeader(200)
		case "down":
			w.WriteHeader(503)
		default:
			w.WriteHeader(400)
			_, _ = io.WriteString(w, `{"reason":"PayloadTooLarge"}`)
		}
	}))
	defer srv.Close()
	a, err := NewAPNs(srv.URL, "com.example.squelch", "KEY1", "TEAM1", p8, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for tok, want := range map[string]Outcome{"good": Sent, "gone": InvalidToken, "bad": InvalidToken, "flaky": Sent, "down": RetryExhausted, "other": Failed} {
		if got, _ := a.Send(ctx, tok, msg); got != want {
			t.Errorf("%s: %s, want %s", tok, got, want)
		}
	}
	// The provider token is cached between sends.
	t1, _ := a.token(false)
	t2, _ := a.token(false)
	if t1 != t2 {
		t.Error("token not cached")
	}
	if _, err := NewAPNs(srv.URL, "t", "k", "t", []byte("junk"), nil); err == nil {
		t.Error("junk key accepted")
	}
}

func TestFCM(t *testing.T) {
	rk, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(rk)
	var tokenCalls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		tokenCalls.Add(1)
		_ = r.ParseForm()
		if r.Form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" || strings.Count(r.Form.Get("assertion"), ".") != 2 {
			w.WriteHeader(400)
			return
		}
		_, _ = io.WriteString(w, `{"access_token":"at-1","expires_in":3600}`)
	})
	mux.HandleFunc("POST /v1/projects/proj/messages:send", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer at-1" {
			w.WriteHeader(401)
			return
		}
		var b struct {
			Message struct {
				Token   string `json:"token"`
				Android struct {
					Priority string `json:"priority"`
				} `json:"android"`
			} `json:"message"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b.Message.Android.Priority != "HIGH" {
			t.Errorf("priority %q", b.Message.Android.Priority)
		}
		switch b.Message.Token {
		case "good":
			_, _ = io.WriteString(w, `{"name":"projects/proj/messages/1"}`)
		case "unreg":
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `{"error":{"code":404,"status":"NOT_FOUND","details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"UNREGISTERED"}]}}`)
		case "busy":
			w.WriteHeader(503)
			_, _ = io.WriteString(w, `{"error":{"code":503,"status":"UNAVAILABLE"}}`)
		default:
			w.WriteHeader(400)
			_, _ = io.WriteString(w, `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"bad payload"}}`)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	sa, _ := json.Marshal(map[string]string{"project_id": "proj", "client_email": "svc@proj.iam.gserviceaccount.com",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), "token_uri": srv.URL + "/token"})
	f, err := NewFCM(srv.URL, "", sa, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for tok, want := range map[string]Outcome{"good": Sent, "unreg": InvalidToken, "busy": RetryExhausted, "other": Failed} {
		if got, _ := f.Send(ctx, tok, msg); got != want {
			t.Errorf("%s: %s, want %s", tok, got, want)
		}
	}
	if tokenCalls.Load() != 1 {
		t.Errorf("access token fetched %d times, want 1 (cached)", tokenCalls.Load())
	}
	if _, err := NewFCM(srv.URL, "", []byte(`{"project_id":"p"}`), nil); err == nil {
		t.Error("incomplete service account accepted")
	}
}

func TestPayloadsCarryNoAircraftIdentity(t *testing.T) {
	a, _ := APNsPayload(msg)
	f, _ := FCMMessage("tok", msg)
	for _, b := range [][]byte{a, f} {
		for _, k := range []string{"icao24", "registration", "owner"} {
			if strings.Contains(string(b), k) {
				t.Errorf("payload has %s: %s", k, b)
			}
		}
	}
}

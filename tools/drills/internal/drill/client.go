// Package drill runs launch-readiness drills against a running Squelch stack:
//
//   - Killswitch (ACCEPTANCE L3, MARKETS_AND_LEGAL rule 3): disabling a feed refuses new stream
//     URLs at once and ends existing playback within 60 s; then the feed is re-enabled.
//   - Legal (ACCEPTANCE L1/L2, rule 1): a UK or Indian audio feed can never exist or be made
//     live, and a pending Canadian feed stays invisible.
//
// Every step is recorded so a failed drill says exactly what broke.
package drill

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// API is a thin client for the endpoints the drills use (contracts/openapi.yaml).
type API struct {
	Base        string // http(s)://host[:port], without /v1
	AdminToken  string // bearer for /v1/admin/* (admin_sso role admin)
	AdminHeader string // header carrying the admin credential (default Authorization: Bearer)
	HTTP        *http.Client
}

// NewAPI normalises the base URL.
func NewAPI(base, adminToken, adminHeader string) *API {
	base = strings.TrimSuffix(strings.TrimSuffix(base, "/"), "/v1")
	return &API{Base: base, AdminToken: adminToken, AdminHeader: adminHeader, HTTP: &http.Client{Timeout: 15 * time.Second}}
}

// Response is a status plus body.
type Response struct {
	Status int
	Body   []byte
	Header http.Header
}

// Problem extracts the RFC 7807 code, if any.
func (r Response) Problem() string {
	var p struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(r.Body, &p)
	return p.Code
}

func (a *API) do(ctx context.Context, method, path, bearer string, admin bool, body any) (Response, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	url := path
	if !strings.HasPrefix(path, "http") {
		url = a.Base + path
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return Response{}, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	switch {
	case admin && a.AdminHeader != "" && !strings.EqualFold(a.AdminHeader, "Authorization"):
		req.Header.Set(a.AdminHeader, a.AdminToken)
	case admin:
		req.Header.Set("Authorization", "Bearer "+a.AdminToken)
	case bearer != "":
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := a.HTTP.Do(req)
	if err != nil {
		return Response{}, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return Response{Status: resp.StatusCode, Body: b, Header: resp.Header}, nil
}

// Session mints an anonymous session and returns the access token.
func (a *API) Session(ctx context.Context, storefront string) (string, error) {
	r, err := a.do(ctx, http.MethodPost, "/v1/session", "", false, map[string]string{
		"device_id": fmt.Sprintf("drill-%d", time.Now().UnixNano()), "storefront": storefront,
	})
	if err != nil {
		return "", err
	}
	if r.Status != http.StatusOK {
		return "", fmt.Errorf("POST /v1/session: HTTP %d %s", r.Status, r.Body)
	}
	var s struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(r.Body, &s); err != nil || s.AccessToken == "" {
		return "", fmt.Errorf("POST /v1/session: bad body %s", r.Body)
	}
	return s.AccessToken, nil
}

// Stream requests a StreamGrant.
func (a *API) Stream(ctx context.Context, token, feed string) (Response, string, error) {
	r, err := a.do(ctx, http.MethodGet, "/v1/feeds/"+feed+"/stream", token, false, nil)
	if err != nil {
		return r, "", err
	}
	var g struct {
		URL string `json:"url"`
	}
	_ = json.Unmarshal(r.Body, &g)
	return r, g.URL, nil
}

// Feed fetches one feed.
func (a *API) Feed(ctx context.Context, token, feed string) (Response, error) {
	return a.do(ctx, http.MethodGet, "/v1/feeds/"+feed, token, false, nil)
}

// Feeds lists feeds with a raw query string (e.g. "airport=EGLL").
func (a *API) Feeds(ctx context.Context, token, query string) (Response, error) {
	return a.do(ctx, http.MethodGet, "/v1/feeds?"+query, token, false, nil)
}

// SetLegalStatus calls PUT /v1/admin/feeds/{id}/legal-status.
func (a *API) SetLegalStatus(ctx context.Context, feed, status, reason string) (Response, error) {
	return a.do(ctx, http.MethodPut, "/v1/admin/feeds/"+feed+"/legal-status", "", true, map[string]string{"legal_status": status, "reason": reason})
}

// Get fetches an absolute URL without auth (relay URLs carry their own signature).
func (a *API) Get(ctx context.Context, url string) (Response, error) {
	return a.do(ctx, http.MethodGet, url, "", false, nil)
}

// Step is one recorded drill action.
type Step struct {
	At     string `json:"at"`
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// Result is a drill's outcome.
type Result struct {
	Drill   string            `json:"drill"`
	Started time.Time         `json:"started"`
	Pass    bool              `json:"pass"`
	Steps   []Step            `json:"steps"`
	Timings map[string]string `json:"timings,omitempty"`
}

func newResult(name string) *Result {
	return &Result{Drill: name, Started: time.Now().UTC(), Pass: true, Timings: map[string]string{}}
}

func (r *Result) step(name string, ok bool, format string, args ...any) bool {
	r.Steps = append(r.Steps, Step{At: time.Now().UTC().Format(time.RFC3339Nano), Name: name, OK: ok, Detail: fmt.Sprintf(format, args...)})
	if !ok {
		r.Pass = false
	}
	return ok
}

// Text renders the steps for a terminal.
func (r *Result) Text() string {
	var b strings.Builder
	verdict := "PASS"
	if !r.Pass {
		verdict = "FAIL"
	}
	fmt.Fprintf(&b, "%s drill: %s\n", r.Drill, verdict)
	for _, s := range r.Steps {
		mark := "ok  "
		if !s.OK {
			mark = "FAIL"
		}
		fmt.Fprintf(&b, "  [%s] %s", mark, s.Name)
		if s.Detail != "" {
			fmt.Fprintf(&b, ": %s", s.Detail)
		}
		fmt.Fprintln(&b)
	}
	for k, v := range r.Timings {
		fmt.Fprintf(&b, "  timing %s = %s\n", k, v)
	}
	return b.String()
}

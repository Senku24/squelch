// Package problem writes RFC 7807 problem+json errors with the contract's machine codes.
package problem

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"
)

// Codes (contracts/openapi.yaml Problem.code).
const (
	InvalidRequest   = "invalid_request"
	Unauthorized     = "unauthorized"
	UpgradeRequired  = "upgrade_required"
	TierWindow       = "tier_window"
	ReplayQuota      = "replay_quota"
	MarketRestricted = "market_restricted"
	FeedDisabled     = "feed_disabled"
	FeedOffline      = "feed_offline"
	NotFound         = "not_found"
	Conflict         = "conflict"
	HomeFeedLocked   = "home_feed_locked"
	RateLimited      = "rate_limited"
	Unavailable      = "unavailable"
)

// Problem is the response body.
type Problem struct {
	Type           string `json:"type"`
	Title          string `json:"title"`
	Status         int    `json:"status"`
	Code           string `json:"code"`
	Detail         string `json:"detail,omitempty"`
	UpgradeContext string `json:"upgrade_context,omitempty"`
	retryAfter     time.Duration
}

var titles = map[string]string{
	InvalidRequest: "Invalid request", Unauthorized: "Unauthorized", UpgradeRequired: "Premium required",
	TierWindow: "Outside your replay window", ReplayQuota: "Daily replays used", MarketRestricted: "Not available in your market",
	FeedDisabled: "Feed unavailable", FeedOffline: "Feed off air", NotFound: "Not found", Conflict: "Conflict",
	HomeFeedLocked: "Home airport recently changed", RateLimited: "Too many requests", Unavailable: "Temporarily unavailable",
}

// New builds a problem.
func New(status int, code, detail string) *Problem {
	return &Problem{Type: "https://squelch.example/problems/" + code, Title: titles[code], Status: status, Code: code, Detail: detail}
}

// WithUpgrade sets the paywall context line.
func (p *Problem) WithUpgrade(ctx string) *Problem { p.UpgradeContext = ctx; return p }

// WithRetryAfter sets Retry-After.
func (p *Problem) WithRetryAfter(d time.Duration) *Problem { p.retryAfter = d; return p }

// Write sends the problem.
func (p *Problem) Write(w http.ResponseWriter) {
	if p.retryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int((p.retryAfter+time.Second-1)/time.Second)))
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(p)
}

// Write is shorthand for New(...).Write(w).
func Write(w http.ResponseWriter, status int, code, detail string) {
	New(status, code, detail).Write(w)
}

package httpapi

import (
	"time"

	"github.com/squelch/squelch/packages/edgekit/urlsign"
	"github.com/squelch/squelch/services/api/internal/store"
)

// Tier rules (docs/BUSINESS_LOGIC.md §5).
const (
	FreeDelaySeconds  = 60
	FreeReplaysPerDay = 3
	FollowFreeSeconds = 120
	HomeFeedInterval  = 7 * 24 * time.Hour
	MaxHistorySpan    = time.Hour
	historyLimit      = 500
)

// Rendition is rt for premium and for a free user's home feed, d60 otherwise. A free token
// never receives rt for any other feed.
func Rendition(t store.Tier, homeFeedID *string, feedID string) string {
	if t.Premium || (homeFeedID != nil && *homeFeedID == feedID) {
		return urlsign.RT
	}
	return urlsign.D60
}

// ReplayWindow is how far back history may start: free and monthly/flight pass 24 h, annual
// (and student annual) 30 days.
func ReplayWindow(t store.Tier) time.Duration {
	if t.Premium && (t.Product == "annual" || t.Product == "student_annual") {
		return 30 * 24 * time.Hour
	}
	return 24 * time.Hour
}

// WindowUpgrade is the paywall context line for a tier_window refusal.
func WindowUpgrade(t store.Tier) string {
	if t.Premium {
		return "Annual keeps 30 days of replay: map, audio and words in sync."
	}
	return "Premium replays the last 24 hours without limits; annual keeps 30 days."
}

// QuotaUpgrade is the paywall context line for a replay_quota refusal.
const QuotaUpgrade = "You've used today's 3 free replays. Premium replays without limits."

package entitlements

import (
	"strings"
	"time"
)

// Status values (db enum entitlement_status).
const (
	statusTrial    = "trial"
	statusActive   = "active"
	statusGrace    = "grace"
	statusExpired  = "expired"
	statusRefunded = "refunded"
)

// flightPassDuration is how long a non-renewing flight pass lasts (docs/BUSINESS_LOGIC.md §7).
const flightPassDuration = 24 * time.Hour

// webhookBody is the RevenueCat v1 webhook envelope.
type webhookBody struct {
	APIVersion string  `json:"api_version"`
	Event      rcEvent `json:"event"`
}

// rcEvent holds the RevenueCat webhook event fields we use. Unknown fields are ignored; the raw
// payload is stored verbatim in store_event.
type rcEvent struct {
	ID                        string   `json:"id"`
	Type                      string   `json:"type"`
	AppUserID                 string   `json:"app_user_id"`
	OriginalAppUserID         string   `json:"original_app_user_id"`
	Aliases                   []string `json:"aliases"`
	TransferredFrom           []string `json:"transferred_from"`
	TransferredTo             []string `json:"transferred_to"`
	ProductID                 string   `json:"product_id"`
	PeriodType                string   `json:"period_type"`
	PurchasedAtMs             int64    `json:"purchased_at_ms"`
	ExpirationAtMs            int64    `json:"expiration_at_ms"`
	GracePeriodExpirationAtMs int64    `json:"grace_period_expiration_at_ms"`
	EventTimestampMs          int64    `json:"event_timestamp_ms"`
	Store                     string   `json:"store"`
	Environment               string   `json:"environment"`
	OriginalTransactionID     string   `json:"original_transaction_id"`
	TransactionID             string   `json:"transaction_id"`
	CancelReason              string   `json:"cancel_reason"`
}

// candidates returns the RevenueCat ids that may identify our user, most specific first.
func (e rcEvent) candidates() []string {
	ids := make([]string, 0, 2+len(e.Aliases))
	ids = append(ids, e.AppUserID, e.OriginalAppUserID)
	ids = append(ids, e.Aliases...)
	return uniqueNonEmpty(ids)
}

// eventAt is the ordering timestamp of an event (entitlement.last_event_at).
func (e rcEvent) eventAt(now time.Time) time.Time {
	switch {
	case e.EventTimestampMs > 0:
		return msTime(e.EventTimestampMs)
	case e.PurchasedAtMs > 0:
		return msTime(e.PurchasedAtMs)
	default:
		return now
	}
}

// productFor maps a store product id to our product. Order matters: "student_annual" must win
// over "annual", and "flight_pass" contains "pass".
func productFor(productID string) string {
	p := strings.ToLower(productID)
	switch {
	case p == "":
		return ""
	case strings.Contains(p, "student"):
		return "student_annual"
	case strings.Contains(p, "annual"), strings.Contains(p, "yearly"):
		return "annual"
	case strings.Contains(p, "monthly"):
		return "monthly"
	case strings.Contains(p, "flight"), strings.Contains(p, "pass"), strings.Contains(p, "24h"):
		return "flight_pass"
	default:
		return ""
	}
}

// storeFor maps a RevenueCat store to the db enum. Webhooks use upper case (APP_STORE), the REST
// API lower case (app_store); both are accepted. Other stores (Stripe, Amazon, Mac App Store) are
// out of scope and return "".
func storeFor(s string) string {
	switch strings.ToUpper(s) {
	case "APP_STORE":
		return "app_store"
	case "PLAY_STORE":
		return "play_store"
	case "PROMOTIONAL":
		return "promotional"
	default:
		return ""
	}
}

// decision is what a webhook event means for one entitlement row.
type decision struct {
	Product     string
	Store       string
	OrigTxID    string
	Status      string
	ExpiresAt   *time.Time
	TrialEndsAt *time.Time
	WillRenew   bool // false once auto-renew is off: the day-5 trial reminder is cancelled
	EventAt     time.Time
}

// skip reasons returned by decide.
const (
	skipNone         = ""
	skipInfoOnly     = "info_only" // TEST, SUBSCRIBER_ALIAS: store only
	skipUnsupported  = "unsupported_type"
	skipProduct      = "unknown_product"
	skipStore        = "unsupported_store"
	skipTransaction  = "missing_transaction"
	skipTransferOnly = "transfer_without_product" // handled by moving rows between users
)

// refundReasons are CANCELLATION cancel_reason values that mean the purchase was refunded.
var refundReasons = map[string]bool{"CUSTOMER_SUPPORT": true, "REFUND": true, "REFUNDED": true}

// decide maps a webhook event to the row it should produce. It is pure so it can be unit tested.
// A non-empty skip reason means "store the event and do nothing else".
func decide(e rcEvent, now time.Time) (decision, string) {
	switch e.Type {
	case "TEST", "SUBSCRIBER_ALIAS":
		return decision{}, skipInfoOnly
	case "INITIAL_PURCHASE", "RENEWAL", "UNCANCELLATION", "PRODUCT_CHANGE", "TRANSFER",
		"CANCELLATION", "BILLING_ISSUE", "EXPIRATION", "NON_RENEWING_PURCHASE":
	default:
		return decision{}, skipUnsupported
	}
	if e.Type == "TRANSFER" && e.ProductID == "" {
		return decision{}, skipTransferOnly
	}

	d := decision{
		Product:  productFor(e.ProductID),
		Store:    storeFor(e.Store),
		OrigTxID: e.OriginalTransactionID,
		EventAt:  e.eventAt(now),
	}
	if d.Product == "" {
		return decision{}, skipProduct
	}
	if d.Store == "" {
		return decision{}, skipStore
	}
	if d.OrigTxID == "" {
		d.OrigTxID = e.TransactionID
	}
	if d.OrigTxID == "" {
		return decision{}, skipTransaction
	}

	expires := optMs(e.ExpirationAtMs)
	trial := strings.EqualFold(e.PeriodType, "TRIAL")
	activeOrTrial := statusActive
	if trial {
		activeOrTrial = statusTrial
		d.TrialEndsAt = expires
	}
	d.ExpiresAt = expires
	d.WillRenew = true

	switch e.Type {
	case "INITIAL_PURCHASE", "RENEWAL", "UNCANCELLATION", "PRODUCT_CHANGE", "TRANSFER":
		d.Status = activeOrTrial
	case "CANCELLATION":
		// Auto-renew off: access continues until expiry. A refund ends it now.
		d.WillRenew = false
		if refundReasons[strings.ToUpper(e.CancelReason)] {
			d.Status = statusRefunded
		} else {
			d.Status = activeOrTrial
		}
	case "BILLING_ISSUE":
		d.Status = statusGrace
		if g := optMs(e.GracePeriodExpirationAtMs); g != nil {
			d.ExpiresAt = g
		}
	case "EXPIRATION":
		d.Status = statusExpired
		d.WillRenew = false
	case "NON_RENEWING_PURCHASE":
		if d.Product != "flight_pass" {
			return decision{}, skipProduct
		}
		d.Status = statusActive
		d.WillRenew = false // a flight pass is a one-off purchase
		d.TrialEndsAt = nil
		start := e.PurchasedAtMs
		if start <= 0 {
			start = d.EventAt.UnixMilli()
		}
		exp := msTime(start).Add(flightPassDuration)
		d.ExpiresAt = &exp
	}
	return d, skipNone
}

// isActive is the rule the API uses for premium tier.
func isActive(status string, expiresAt *time.Time, now time.Time) bool {
	switch status {
	case statusTrial, statusActive, statusGrace:
		return expiresAt == nil || expiresAt.After(now)
	default:
		return false
	}
}

func msTime(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

func optMs(ms int64) *time.Time {
	if ms <= 0 {
		return nil
	}
	t := msTime(ms)
	return &t
}

func uniqueNonEmpty(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := in[:0:0]
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

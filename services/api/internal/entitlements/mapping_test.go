package entitlements

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func ms(t time.Time) int64 { return t.UnixMilli() }

func TestProductFor(t *testing.T) {
	cases := map[string]string{
		"squelch_student_annual":    "student_annual",
		"com.squelch.annual":        "annual",
		"squelch_yearly_v2":         "annual",
		"Squelch_Monthly":           "monthly",
		"squelch_flight_pass":       "flight_pass",
		"squelch.pass":              "flight_pass",
		"squelch_24h":               "flight_pass",
		"squelch_lifetime":          "",
		"":                          "",
		"squelch_student_annual_v3": "student_annual",
	}
	for in, want := range cases {
		if got := productFor(in); got != want {
			t.Errorf("productFor(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStoreFor(t *testing.T) {
	cases := map[string]string{
		"APP_STORE": "app_store", "app_store": "app_store", "PLAY_STORE": "play_store",
		"play_store": "play_store", "PROMOTIONAL": "promotional", "STRIPE": "", "MAC_APP_STORE": "", "AMAZON": "", "": "",
	}
	for in, want := range cases {
		if got := storeFor(in); got != want {
			t.Errorf("storeFor(%q) = %q, want %q", in, got, want)
		}
	}
}

func baseEvent(typ string) rcEvent {
	return rcEvent{
		ID: "ev", Type: typ, AppUserID: "u", ProductID: "squelch_annual", PeriodType: "NORMAL",
		PurchasedAtMs: ms(t0), ExpirationAtMs: ms(t0.Add(365 * 24 * time.Hour)), EventTimestampMs: ms(t0.Add(time.Second)),
		Store: "APP_STORE", OriginalTransactionID: "otx", TransactionID: "tx",
	}
}

func TestDecideStatuses(t *testing.T) {
	exp := t0.Add(365 * 24 * time.Hour)
	cases := []struct {
		name       string
		mut        func(*rcEvent)
		wantStatus string
		wantSkip   string
		wantTrial  bool
	}{
		{"initial", func(e *rcEvent) { e.Type = "INITIAL_PURCHASE" }, statusActive, "", false},
		{"initial trial", func(e *rcEvent) { e.Type = "INITIAL_PURCHASE"; e.PeriodType = "TRIAL" }, statusTrial, "", true},
		{"renewal", func(e *rcEvent) { e.Type = "RENEWAL" }, statusActive, "", false},
		{"uncancel", func(e *rcEvent) { e.Type = "UNCANCELLATION" }, statusActive, "", false},
		{"product change", func(e *rcEvent) { e.Type = "PRODUCT_CHANGE" }, statusActive, "", false},
		{"transfer with product", func(e *rcEvent) { e.Type = "TRANSFER" }, statusActive, "", false},
		{"transfer without product", func(e *rcEvent) { e.Type = "TRANSFER"; e.ProductID = "" }, "", skipTransferOnly, false},
		{"cancel keeps access", func(e *rcEvent) { e.Type = "CANCELLATION"; e.CancelReason = "UNSUBSCRIBE" }, statusActive, "", false},
		{"cancel in trial keeps trial", func(e *rcEvent) { e.Type = "CANCELLATION"; e.PeriodType = "TRIAL" }, statusTrial, "", true},
		{"refund", func(e *rcEvent) { e.Type = "CANCELLATION"; e.CancelReason = "CUSTOMER_SUPPORT" }, statusRefunded, "", false},
		{"billing issue", func(e *rcEvent) { e.Type = "BILLING_ISSUE" }, statusGrace, "", false},
		{"expiration", func(e *rcEvent) { e.Type = "EXPIRATION" }, statusExpired, "", false},
		{"test", func(e *rcEvent) { e.Type = "TEST" }, "", skipInfoOnly, false},
		{"alias", func(e *rcEvent) { e.Type = "SUBSCRIBER_ALIAS" }, "", skipInfoOnly, false},
		{"unknown type", func(e *rcEvent) { e.Type = "SUBSCRIPTION_PAUSED" }, "", skipUnsupported, false},
		{"unknown product", func(e *rcEvent) { e.Type = "RENEWAL"; e.ProductID = "lifetime" }, "", skipProduct, false},
		{"stripe", func(e *rcEvent) { e.Type = "RENEWAL"; e.Store = "STRIPE" }, "", skipStore, false},
		{"no tx", func(e *rcEvent) { e.Type = "RENEWAL"; e.OriginalTransactionID = ""; e.TransactionID = "" }, "", skipTransaction, false},
		{"non renewing non pass", func(e *rcEvent) { e.Type = "NON_RENEWING_PURCHASE" }, "", skipProduct, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := baseEvent("")
			c.mut(&e)
			d, skip := decide(e, t0)
			if skip != c.wantSkip {
				t.Fatalf("skip = %q, want %q", skip, c.wantSkip)
			}
			if skip != "" {
				return
			}
			if d.Status != c.wantStatus {
				t.Fatalf("status = %q, want %q", d.Status, c.wantStatus)
			}
			if d.Product != "annual" || d.Store != "app_store" || d.OrigTxID != "otx" {
				t.Fatalf("bad identity: %+v", d)
			}
			if !d.EventAt.Equal(t0.Add(time.Second)) {
				t.Fatalf("event at = %v", d.EventAt)
			}
			if d.ExpiresAt == nil || !d.ExpiresAt.Equal(exp) {
				t.Fatalf("expires = %v, want %v", d.ExpiresAt, exp)
			}
			if c.wantTrial != (d.TrialEndsAt != nil) {
				t.Fatalf("trial_ends_at = %v, want set=%v", d.TrialEndsAt, c.wantTrial)
			}
		})
	}
}

func TestDecideBillingIssueUsesGraceExpiry(t *testing.T) {
	e := baseEvent("BILLING_ISSUE")
	grace := t0.Add(16 * 24 * time.Hour)
	e.GracePeriodExpirationAtMs = ms(grace)
	d, _ := decide(e, t0)
	if d.Status != statusGrace || !d.ExpiresAt.Equal(grace) {
		t.Fatalf("got %s %v", d.Status, d.ExpiresAt)
	}
}

func TestDecideFlightPass(t *testing.T) {
	e := baseEvent("NON_RENEWING_PURCHASE")
	e.ProductID = "squelch_flight_pass_24h"
	e.ExpirationAtMs = 0
	e.OriginalTransactionID = ""
	d, skip := decide(e, t0)
	if skip != "" {
		t.Fatal(skip)
	}
	if d.Product != "flight_pass" || d.Status != statusActive || d.OrigTxID != "tx" {
		t.Fatalf("got %+v", d)
	}
	if !d.ExpiresAt.Equal(t0.Add(24 * time.Hour)) {
		t.Fatalf("expires %v", d.ExpiresAt)
	}
}

func TestEventAtFallbacks(t *testing.T) {
	e := rcEvent{PurchasedAtMs: ms(t0)}
	if !e.eventAt(time.Time{}).Equal(t0) {
		t.Fatal("want purchased_at fallback")
	}
	now := t0.Add(time.Hour)
	if !(rcEvent{}).eventAt(now).Equal(now) {
		t.Fatal("want now fallback")
	}
}

func TestCandidates(t *testing.T) {
	e := rcEvent{AppUserID: "a", OriginalAppUserID: "b", Aliases: []string{"b", "c", "", "a"}}
	if got := e.candidates(); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Fatalf("got %v", got)
	}
}

func TestIsActive(t *testing.T) {
	future, past := t0.Add(time.Hour), t0.Add(-time.Hour)
	cases := []struct {
		s    string
		exp  *time.Time
		want bool
	}{
		{statusActive, &future, true}, {statusTrial, &future, true}, {statusGrace, &future, true},
		{statusActive, nil, true}, {statusActive, &past, false}, {statusExpired, &future, false},
		{statusRefunded, nil, false},
	}
	for _, c := range cases {
		if got := isActive(c.s, c.exp, t0); got != c.want {
			t.Errorf("isActive(%s,%v) = %v", c.s, c.exp, got)
		}
	}
}

func TestIsUUID(t *testing.T) {
	if !isUUID("0193b0f4-2222-7a10-9a2b-3c4d5e6f7a8b") || !isUUID("0193B0F4-2222-7A10-9A2B-3C4D5E6F7A8B") {
		t.Fatal("valid uuid rejected")
	}
	for _, s := range []string{"", "$RCAnonymousID:abc", "0193b0f4-2222-7a10-9a2b-3c4d5e6f7a8", "0193b0f4x2222-7a10-9a2b-3c4d5e6f7a8b"} {
		if isUUID(s) {
			t.Fatalf("%q accepted", s)
		}
	}
}

// The outbox payload must have exactly the keys of the contract example.
func TestChangePayloadMatchesContractExample(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "contracts", "examples", "topics", "entitlement.changes.json"))
	if err != nil {
		t.Fatal(err)
	}
	var example map[string]any
	if err := json.Unmarshal(raw, &example); err != nil {
		t.Fatal(err)
	}
	trial := time.Date(2026, 12, 16, 16, 34, 12, 0, time.UTC)
	b, err := marshalChange(rowState{UserID: "0193b0f4-2222-7a10-9a2b-3c4d5e6f7a8b", Product: "annual", Status: "trial", TrialEndsAt: &trial, WillRenew: true})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(keys(got), keys(example)) {
		t.Fatalf("keys %v, contract %v", keys(got), keys(example))
	}
	if !reflect.DeepEqual(got, example) {
		t.Fatalf("payload %s, contract %s", b, raw)
	}
}

func keys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestDesiredFromSubscriber(t *testing.T) {
	now := t0
	future := now.Add(30 * 24 * time.Hour)
	later := now.Add(60 * 24 * time.Hour)
	past := now.Add(-48 * time.Hour)
	grace := now.Add(3 * 24 * time.Hour)
	purchase := now.Add(-2 * time.Hour)
	oldPass := now.Add(-72 * time.Hour)
	var resp subscriberResponse
	resp.Subscriber.Subscriptions = map[string]rcSubscription{
		"squelch_monthly":        {ExpiresDate: &future, OriginalPurchaseDate: &past, PeriodType: "normal", Store: "app_store"},
		"squelch_monthly_v2":     {ExpiresDate: &later, PeriodType: "normal", Store: "app_store"}, // later wins
		"squelch_annual":         {ExpiresDate: &future, PeriodType: "trial", Store: "play_store"},
		"squelch_student_annual": {ExpiresDate: &past, GracePeriodExpiresDate: &grace, Store: "app_store"},
		"squelch_yearly":         {ExpiresDate: &future, Store: "app_store", RefundedAt: &past},
		"squelch_lifetime":       {Store: "app_store"}, // unknown product
		"squelch_monthly_web":    {ExpiresDate: &future, Store: "stripe"},
	}
	resp.Subscriber.NonSubscriptions = map[string][]rcNonSub{
		"squelch_flight_pass": {{ID: "old", PurchaseDate: &oldPass, Store: "play_store"}, {ID: "new", PurchaseDate: &purchase, Store: "play_store"}},
	}
	got := desiredFromSubscriber(resp, now)
	if len(got) != 5 {
		t.Fatalf("got %d entries: %+v", len(got), got)
	}
	check := func(k prodStore, status string, exp *time.Time, trial bool) {
		t.Helper()
		d, ok := got[k]
		if !ok {
			t.Fatalf("missing %v", k)
		}
		if d.Status != status || !timeEq(d.ExpiresAt, exp) || (d.TrialEndsAt != nil) != trial {
			t.Fatalf("%v = %+v, want %s %v trial=%v", k, d, status, exp, trial)
		}
	}
	check(prodStore{"monthly", "app_store"}, statusActive, &later, false)
	check(prodStore{"annual", "play_store"}, statusTrial, &future, true)
	check(prodStore{"student_annual", "app_store"}, statusGrace, &grace, false)
	check(prodStore{"annual", "app_store"}, statusRefunded, &future, false)
	passExp := purchase.Add(24 * time.Hour)
	check(prodStore{"flight_pass", "play_store"}, statusActive, &passExp, false)
	if got[prodStore{"flight_pass", "play_store"}].SynthTx != "rc:squelch_flight_pass:new" {
		t.Fatalf("synth tx %q", got[prodStore{"flight_pass", "play_store"}].SynthTx)
	}
}

func TestSameEntitlement(t *testing.T) {
	now := t0
	exp := now.Add(time.Hour)
	expMs := exp.Add(400 * time.Millisecond)
	past := now.Add(-time.Hour)
	pastOther := now.Add(-2 * time.Hour)
	if !sameEntitlement(statusActive, &expMs, desiredState{Status: statusActive, ExpiresAt: &exp}, now) {
		t.Fatal("sub-second difference should match")
	}
	if !sameEntitlement(statusActive, &past, desiredState{Status: statusExpired, ExpiresAt: &pastOther}, now) {
		t.Fatal("lapsed active should equal expired")
	}
	if sameEntitlement(statusActive, &past, desiredState{Status: statusActive, ExpiresAt: &exp}, now) {
		t.Fatal("missed renewal should mismatch")
	}
	if sameEntitlement(statusActive, &exp, desiredState{Status: statusRefunded, ExpiresAt: &exp}, now) {
		t.Fatal("refund should mismatch")
	}
	if sameEntitlement(statusActive, nil, desiredState{Status: statusActive, ExpiresAt: &exp}, now) {
		t.Fatal("nil vs set expiry should mismatch")
	}
}

func TestDecideWillRenew(t *testing.T) {
	for typ, want := range map[string]bool{
		"INITIAL_PURCHASE": true, "RENEWAL": true, "UNCANCELLATION": true, "BILLING_ISSUE": true,
		"CANCELLATION": false, "EXPIRATION": false,
	} {
		e := baseEvent("")
		e.Type, e.PeriodType = typ, "TRIAL"
		if d, _ := decide(e, t0); d.WillRenew != want {
			t.Errorf("%s: will_renew = %v, want %v", typ, d.WillRenew, want)
		}
	}
}

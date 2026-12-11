package config

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func base() map[string]string {
	return map[string]string{"DATABASE_URL": "postgres://x", "KAFKA_BROKERS": "a:9092, b:9092"}
}

func TestDefaults(t *testing.T) {
	c, err := Load(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Brokers) != 2 || len(c.Roles) != 3 || !c.Has(RoleFanout) || !c.Has(RoleSender) || !c.Has(RoleTrial) {
		t.Fatalf("%+v", c)
	}
	if c.Group(RoleSender) != "notifier-sender" || c.EventsTopic != "events.confirmed" || c.PushTopic != "push.requests" ||
		c.EntitlementsTopic != "entitlement.changes" || c.MetricsAddr != "127.0.0.1:9117" {
		t.Fatalf("%+v", c)
	}
	if c.MaxEventAge != 30*time.Minute || c.SchedulerEvery != time.Minute || c.DefaultDailyCap != 5 || c.SendConcurrency != 32 {
		t.Fatalf("%+v", c)
	}
	if c.APNsConfigured() || c.FCMConfigured() || c.APNsURL() != "https://api.sandbox.push.apple.com" {
		t.Fatal("no credentials means dry run on the sandbox endpoint")
	}
	if c.AppName != "Squelch" || c.DeepLinkScheme != "squelch" {
		t.Fatalf("%+v", c)
	}
}

func TestCredentialForms(t *testing.T) {
	pem := "-----BEGIN PRIVATE KEY-----\\nabc\\n-----END PRIVATE KEY-----"
	m := base()
	m["APNS_KEY_ID"], m["APNS_TEAM_ID"], m["APNS_KEY"], m["APNS_ENV"] = "K1", "T1", pem, "production"
	dir := t.TempDir()
	p := filepath.Join(dir, "sa.json")
	if err := os.WriteFile(p, []byte(`{"project_id":"p"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m["FCM_SERVICE_ACCOUNT"] = p
	c, err := Load(env(m))
	if err != nil {
		t.Fatal(err)
	}
	if !c.APNsConfigured() || string(c.APNsKey) != "-----BEGIN PRIVATE KEY-----\nabc\n-----END PRIVATE KEY-----" {
		t.Fatalf("apns key %q", c.APNsKey)
	}
	if c.APNsURL() != "https://api.push.apple.com" || string(c.FCMServiceAccount) != `{"project_id":"p"}` {
		t.Fatalf("%+v", c)
	}
	m["FCM_SERVICE_ACCOUNT"] = base64.StdEncoding.EncodeToString([]byte(`{"a":1}`))
	if c, err = Load(env(m)); err != nil || string(c.FCMServiceAccount) != `{"a":1}` {
		t.Fatalf("base64: %v %q", err, c.FCMServiceAccount)
	}
}

func TestRoles(t *testing.T) {
	m := base()
	m["NOTIFIER_ROLES"] = "sender, sender"
	c, err := Load(env(m))
	if err != nil || len(c.Roles) != 1 || !c.Has(RoleSender) || c.Has(RoleFanout) {
		t.Fatalf("%v %+v", err, c)
	}
}

func TestRejects(t *testing.T) {
	cases := map[string]map[string]string{
		"missing db":      {"DATABASE_URL": "", "KAFKA_BROKERS": "a:1"},
		"missing brokers": {"KAFKA_BROKERS": ""},
		"bad role":        {"NOTIFIER_ROLES": "fanout,email"},
		"partial apns":    {"APNS_KEY_ID": "K1"},
		"bad apns env":    {"APNS_ENV": "staging"},
		"bad duration":    {"NOTIFIER_MAX_EVENT_AGE": "soon"},
		"cap too high":    {"NOTIFIER_DEFAULT_DAILY_CAP": "50"},
		"bad rate":        {"NOTIFIER_SEND_RATE": "0"},
		"plain http apns": {"APNS_BASE_URL": "http://apns.example.com"},
		"bad scheme":      {"DEEP_LINK_SCHEME": "Squelch://"},
		"bad secret":      {"FCM_SERVICE_ACCOUNT": "not-a-file-or-base64!"},
	}
	for name, extra := range cases {
		m := base()
		for k, v := range extra {
			m[k] = v
		}
		if _, err := Load(env(m)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	m := base()
	m["APNS_BASE_URL"] = "http://127.0.0.1:8443"
	if _, err := Load(env(m)); err != nil {
		t.Errorf("localhost http override for tests: %v", err)
	}
}

package config

import (
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestDefaults(t *testing.T) {
	c, err := Load(env(map[string]string{
		"DATABASE_URL": "postgres://x", "REDIS_URL": "redis://x", "INTERNAL_TOKEN": "t", "URL_SIGNING_KEY_CURRENT": "k",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.FeedRefresh != 10*time.Second || c.JitterMs != 200 || c.Retention != 120*time.Second || c.FFmpeg != "ffmpeg" || c.Addr != ":8088" {
		t.Fatalf("%+v", c)
	}
}

func TestValidation(t *testing.T) {
	_, err := Load(env(map[string]string{"RELAY_FEED_REFRESH": "90s", "RELAY_JITTER_MS": "abc"}))
	if err == nil {
		t.Fatal("accepted")
	}
	for _, want := range []string{"DATABASE_URL", "REDIS_URL", "INTERNAL_TOKEN", "URL_SIGNING_KEY_CURRENT", "RELAY_FEED_REFRESH", "RELAY_JITTER_MS"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %s: %v", want, err)
		}
	}
}

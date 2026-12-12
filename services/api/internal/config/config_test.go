package config

import (
	"strings"
	"testing"
	"time"
)

func base() map[string]string {
	return map[string]string{
		"DATABASE_URL": "postgres://x", "REDIS_URL": "redis://x", "URL_SIGNING_KEY_CURRENT": "0123456789abcdef",
		"S3_ENDPOINT": "http://minio:9000", "S3_BUCKET": "b", "REVENUECAT_WEBHOOK_SECRET": "s",
		"JWT_SIGNING_KEY": strings.Repeat("k", 32),
	}
}

func TestLoad(t *testing.T) {
	c, err := Load(func(k string) string { return base()[k] })
	if err != nil {
		t.Fatal(err)
	}
	if c.AccessTTL != 15*time.Minute || c.Addr != ":8080" || c.RateLimit != 600 || c.S3PublicEndpoint != "http://minio:9000" {
		t.Fatalf("defaults: %+v", c)
	}
	if c.WSFreeDelay != 60*time.Second || c.WSHomeRadiusNM != 30 || c.BlocklistEvery != time.Minute {
		t.Fatalf("ws defaults: %+v", c)
	}
	for k, v := range map[string]string{"JWT_SIGNING_KEY": "short", "API_ACCESS_TTL": "x", "RELAY_PUBLIC_URL": "ftp://x", "DATABASE_URL": "", "API_RATE_LIMIT_PER_MIN": "0",
		"WS_FREE_DELAY": "1500ms", "WS_HOME_RADIUS_NM": "-1", "BLOCKLIST_REFRESH_EVERY": "0s"} {
		m := base()
		m[k] = v
		if _, err := Load(func(key string) string { return m[key] }); err == nil || !strings.Contains(err.Error(), strings.Split(k, "_URL")[0]) {
			t.Errorf("%s=%q: err = %v", k, v, err)
		}
	}
}

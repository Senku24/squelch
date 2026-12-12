package config

import (
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func base() map[string]string {
	return map[string]string{
		"DATABASE_URL": "postgres://x", "REDIS_URL": "redis://x", "KAFKA_BROKERS": "a:9092, b:9092",
		"S3_ENDPOINT": "http://minio:9000", "S3_BUCKET": "audio", "INTERNAL_TOKEN": "0123456789abcdef",
		"INGEST_DEV_PKI": "true",
	}
}

func TestLoadDefaults(t *testing.T) {
	c, err := Load(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	if c.EdgeAddr != ":7443" || c.AckInterval != 2*time.Second || c.S3Region != "us-east-1" || len(c.Brokers) != 2 || c.Brokers[1] != "b:9092" {
		t.Fatalf("defaults: %+v", c)
	}
	if len(c.UploadSecret) != 64 {
		t.Fatal("upload secret not generated")
	}
}

func TestLoadErrors(t *testing.T) {
	cases := map[string]func(m map[string]string){
		"DATABASE_URL is required":  func(m map[string]string) { delete(m, "DATABASE_URL") },
		"KAFKA_BROKERS is required": func(m map[string]string) { m["KAFKA_BROKERS"] = " , " },
		"EDGE_TLS_CERT":             func(m map[string]string) { delete(m, "INGEST_DEV_PKI") },
		"INGEST_PUBLIC_URL":         func(m map[string]string) { m["INGEST_PUBLIC_URL"] = "http://x" },
		"INTERNAL_TOKEN must be at": func(m map[string]string) { m["INTERNAL_TOKEN"] = "short" },
		"INGEST_ACK_INTERVAL":       func(m map[string]string) { m["INGEST_ACK_INTERVAL"] = "-1s" },
		"INGEST_LIVE_URL must be":   func(m map[string]string) { m["INGEST_LIVE_URL"] = "ftp://x" },
	}
	for want, mut := range cases {
		m := base()
		mut(m)
		if _, err := Load(env(m)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v", want, err)
		}
	}
}

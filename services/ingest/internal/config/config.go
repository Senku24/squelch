// Package config reads ingest settings from the environment (services/ingest/.env.example).
package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
)

// Config is the ingest configuration.
type Config struct {
	InstanceID   string        // INGEST_INSTANCE_ID, default hostname
	EdgeAddr     string        // INGEST_EDGE_ADDR: mTLS edge WebSocket + backfill uploads
	PublicURL    string        // INGEST_PUBLIC_URL: https base the edge reaches (put_url)
	InternalAddr string        // INGEST_INTERNAL_ADDR: relay live streams (never public)
	LiveURL      string        // INGEST_LIVE_URL: advertised in the feed lease
	MetricsAddr  string        // INGEST_METRICS_ADDR: /metrics /healthz /readyz
	DevPKI       bool          // INGEST_DEV_PKI: dev certificates (local only)
	TLSCert      string        // EDGE_TLS_CERT
	TLSKey       string        // EDGE_TLS_KEY
	CACert       string        // EDGE_CA_CERT
	InternalTok  string        // INTERNAL_TOKEN
	UploadSecret string        // INGEST_UPLOAD_SECRET: HMAC key for put_url, shared by instances
	AckInterval  time.Duration // INGEST_ACK_INTERVAL, default 2s (contract)
	DatabaseURL  string        // DATABASE_URL
	RedisURL     string        // REDIS_URL
	Brokers      []string      // KAFKA_BROKERS (comma separated)
	S3Endpoint   string        // S3_ENDPOINT
	S3Bucket     string        // S3_BUCKET
	S3AccessKey  string        // S3_ACCESS_KEY
	S3SecretKey  string        // S3_SECRET_KEY
	S3Region     string        // S3_REGION, default us-east-1
}

// FromEnv reads and validates the configuration.
func FromEnv() (*Config, error) { return Load(os.Getenv) }

// Load reads the configuration through getenv (tests pass a map).
func Load(getenv func(string) string) (*Config, error) {
	get := func(k, def string) string {
		if v := strings.TrimSpace(getenv(k)); v != "" {
			return v
		}
		return def
	}
	host, _ := os.Hostname()
	c := &Config{
		InstanceID:   get("INGEST_INSTANCE_ID", host),
		EdgeAddr:     get("INGEST_EDGE_ADDR", ":7443"),
		PublicURL:    strings.TrimRight(get("INGEST_PUBLIC_URL", "https://localhost:7443"), "/"),
		InternalAddr: get("INGEST_INTERNAL_ADDR", ":8090"),
		LiveURL:      strings.TrimRight(get("INGEST_LIVE_URL", "http://localhost:8090"), "/"),
		MetricsAddr:  get("INGEST_METRICS_ADDR", "127.0.0.1:9111"),
		DevPKI:       get("INGEST_DEV_PKI", "false") == "true",
		TLSCert:      get("EDGE_TLS_CERT", ""),
		TLSKey:       get("EDGE_TLS_KEY", ""),
		CACert:       get("EDGE_CA_CERT", ""),
		InternalTok:  get("INTERNAL_TOKEN", ""),
		UploadSecret: get("INGEST_UPLOAD_SECRET", ""),
		DatabaseURL:  get("DATABASE_URL", ""),
		RedisURL:     get("REDIS_URL", ""),
		S3Endpoint:   get("S3_ENDPOINT", ""),
		S3Bucket:     get("S3_BUCKET", ""),
		S3AccessKey:  get("S3_ACCESS_KEY", ""),
		S3SecretKey:  get("S3_SECRET_KEY", ""),
		S3Region:     get("S3_REGION", "us-east-1"),
	}
	for _, b := range strings.Split(get("KAFKA_BROKERS", ""), ",") {
		if b = strings.TrimSpace(b); b != "" {
			c.Brokers = append(c.Brokers, b)
		}
	}
	var err error
	if c.AckInterval, err = time.ParseDuration(get("INGEST_ACK_INTERVAL", "2s")); err != nil || c.AckInterval <= 0 {
		return nil, fmt.Errorf("INGEST_ACK_INTERVAL: invalid duration")
	}
	if c.UploadSecret == "" {
		// A per-process secret only works with one instance; production sets a shared one.
		b := make([]byte, 32)
		_, _ = rand.Read(b)
		c.UploadSecret = hex.EncodeToString(b)
	}
	return c, c.Validate()
}

// Validate checks required settings.
func (c *Config) Validate() error {
	var errs []error
	need := map[string]string{
		"DATABASE_URL": c.DatabaseURL, "REDIS_URL": c.RedisURL, "S3_ENDPOINT": c.S3Endpoint,
		"S3_BUCKET": c.S3Bucket, "INTERNAL_TOKEN": c.InternalTok,
	}
	for k, v := range need {
		if v == "" {
			errs = append(errs, fmt.Errorf("%s is required", k))
		}
	}
	if len(c.Brokers) == 0 {
		errs = append(errs, errors.New("KAFKA_BROKERS is required"))
	}
	if !c.DevPKI && (c.TLSCert == "" || c.TLSKey == "" || c.CACert == "") {
		errs = append(errs, errors.New("EDGE_TLS_CERT, EDGE_TLS_KEY and EDGE_CA_CERT are required unless INGEST_DEV_PKI=true"))
	}
	if u, err := url.Parse(c.PublicURL); err != nil || u.Scheme != "https" || u.Host == "" {
		errs = append(errs, errors.New("INGEST_PUBLIC_URL must be an https URL"))
	}
	if u, err := url.Parse(c.LiveURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		errs = append(errs, errors.New("INGEST_LIVE_URL must be an http(s) URL"))
	}
	if len(c.InternalTok) > 0 && len(c.InternalTok) < 16 {
		errs = append(errs, errors.New("INTERNAL_TOKEN must be at least 16 characters"))
	}
	return errors.Join(errs...)
}

// Package config loads and validates the per-site edge daemon configuration (YAML).
package config

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/squelch/squelch/packages/edgekit/devpki"
)

// Config is one receiver site.
type Config struct {
	Site       string `yaml:"site"`        // site name; selects the dev certificate with dev_pki
	ReceiverID string `yaml:"receiver_id"` // receiver row id (UUID); defaults from the dev PKI table
	IngestURL  string `yaml:"ingest_url"`  // wss://.../v1/edge
	Encoding   string `yaml:"encoding"`    // cbor (default) | json (dev)
	TLS        TLS    `yaml:"tls"`

	DataDir    string  `yaml:"data_dir"`    // ring buffer and state
	RetentionH float64 `yaml:"retention_h"` // default 72
	RingMaxMB  int64   `yaml:"ring_max_mb"` // total cap across feeds, default 4096

	ClockSource string `yaml:"clock_source"` // gps | ntp (default)
	// MaxClockDriftMs re-anchors a feed's sample clock to the system clock when they drift apart
	// by more than this while the squelch is closed. 0 disables re-anchoring (tests that feed
	// audio faster than real time).
	MaxClockDriftMs int64 `yaml:"max_clock_drift_ms"`

	MetricsAddr string  `yaml:"metrics_addr"` // Prometheus /metrics, /healthz, /readyz; default 127.0.0.1:9108
	AllowReboot bool    `yaml:"allow_reboot"` // honour the reboot command (systemctl reboot)
	Reconnect   Backoff `yaml:"reconnect"`
	Squelch     Squelch `yaml:"squelch"`
	Feeds       []Feed  `yaml:"feeds"`
	ADSB        *ADSB   `yaml:"adsb"`
}

// TLS selects the client certificate. Exactly one of dev_pki or cert/key/ca.
type TLS struct {
	Cert       string `yaml:"cert"`
	Key        string `yaml:"key"`
	CA         string `yaml:"ca"`
	ServerName string `yaml:"server_name"` // override SNI / verification name
	// DevPKI uses packages/edgekit/devpki (deterministic, public keys). Allowed only for local
	// ingest hosts; never in production.
	DevPKI bool `yaml:"dev_pki"`
}

// Backoff is the reconnect backoff (exponential, full jitter).
type Backoff struct {
	MinMs int64 `yaml:"min_ms"` // default 1000
	MaxMs int64 `yaml:"max_ms"` // default 60000
}

// Squelch parameters (contracts/edge-protocol.md "Squelch").
type Squelch struct {
	OpenAboveNoiseDB  float64 `yaml:"open_above_noise_db"`  // default 8
	CloseAboveNoiseDB float64 `yaml:"close_above_noise_db"` // default 5
	HangMs            int     `yaml:"hang_ms"`              // default 300
	StuckAfterS       float64 `yaml:"stuck_after_s"`        // default 60
	ResquelchStepDB   float64 `yaml:"resquelch_step_db"`    // default 3
	MaxOffsetDB       float64 `yaml:"max_offset_db"`        // default 15
	OffsetDecayS      float64 `yaml:"offset_decay_s"`       // remove one step after this long without a forced re-squelch; default 600
	PreRollMs         int     `yaml:"pre_roll_ms"`          // audio kept before the open; default 40
	AttackFrames      int     `yaml:"attack_frames"`        // frames above the open threshold to open; default 2
}

// Feed is one frequency.
type Feed struct {
	ID           string   `yaml:"id"`
	Label        string   `yaml:"label"`
	FrequencyKHz int      `yaml:"frequency_khz"`
	Input        Input    `yaml:"input"`
	Squelch      *Squelch `yaml:"squelch"` // per-feed override of non-zero fields
}

// Input is a PCM source: 16-bit little-endian, 16 kHz, mono, squelch disabled.
type Input struct {
	Kind    string   `yaml:"kind"`    // rtl_fm | soapy | tcp | command
	Device  string   `yaml:"device"`  // rtl_fm -d (index or serial); soapy: device args, e.g. driver=airspy
	GainDB  *float64 `yaml:"gain_db"` // nil = automatic gain
	PPM     int      `yaml:"ppm"`     // frequency correction
	Addr    string   `yaml:"addr"`    // tcp: host:port
	Command []string `yaml:"command"` // command: argv writing PCM to stdout
	StallS  float64  `yaml:"stall_s"` // restart the input after this long without data; default 10
}

// ADSB is the local decoder.
type ADSB struct {
	Kind   string `yaml:"kind"`    // readsb_json
	URL    string `yaml:"url"`     // http://127.0.0.1:8080/data/aircraft.json
	File   string `yaml:"file"`    // or a file readsb writes, e.g. /run/readsb/aircraft.json
	PollMs int    `yaml:"poll_ms"` // default 1000
}

// Input kinds.
const (
	InputRTLFM   = "rtl_fm"
	InputSoapy   = "soapy"
	InputTCP     = "tcp"
	InputCommand = "command"
)

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// localHosts may use the dev PKI.
var localHosts = map[string]bool{"localhost": true, "127.0.0.1": true, "::1": true, "ingest": true, "sink": true, "simulator-sink": true}

// Load reads, defaults and validates a config file.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c, err := Parse(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Parse decodes YAML (unknown keys are errors), applies defaults and validates.
func Parse(b []byte) (*Config, error) {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var c Config
	if err := dec.Decode(&c); err != nil {
		return nil, err
	}
	c.Defaults()
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

// DefaultSquelch is the contract's squelch.
func DefaultSquelch() Squelch {
	return Squelch{OpenAboveNoiseDB: 8, CloseAboveNoiseDB: 5, HangMs: 300, StuckAfterS: 60, ResquelchStepDB: 3,
		MaxOffsetDB: 15, OffsetDecayS: 600, PreRollMs: 40, AttackFrames: 2}
}

// Merge returns s with the non-zero fields of o applied.
func (s Squelch) Merge(o *Squelch) Squelch {
	if o == nil {
		return s
	}
	set := func(dst *float64, v float64) {
		if v != 0 {
			*dst = v
		}
	}
	set(&s.OpenAboveNoiseDB, o.OpenAboveNoiseDB)
	set(&s.CloseAboveNoiseDB, o.CloseAboveNoiseDB)
	set(&s.StuckAfterS, o.StuckAfterS)
	set(&s.ResquelchStepDB, o.ResquelchStepDB)
	set(&s.MaxOffsetDB, o.MaxOffsetDB)
	set(&s.OffsetDecayS, o.OffsetDecayS)
	if o.HangMs != 0 {
		s.HangMs = o.HangMs
	}
	if o.PreRollMs != 0 {
		s.PreRollMs = o.PreRollMs
	}
	if o.AttackFrames != 0 {
		s.AttackFrames = o.AttackFrames
	}
	return s
}

// Defaults fills unset fields.
func (c *Config) Defaults() {
	if c.ReceiverID == "" && c.TLS.DevPKI {
		c.ReceiverID = devpki.Receivers[c.Site]
	}
	if c.Encoding == "" {
		c.Encoding = "cbor"
	}
	if c.DataDir == "" {
		c.DataDir = "/var/lib/squelch-edge"
	}
	if c.RetentionH == 0 {
		c.RetentionH = 72
	}
	if c.RingMaxMB == 0 {
		c.RingMaxMB = 4096
	}
	if c.ClockSource == "" {
		c.ClockSource = "ntp"
	}
	if c.MetricsAddr == "" {
		c.MetricsAddr = "127.0.0.1:9108"
	}
	if c.Reconnect.MinMs == 0 {
		c.Reconnect.MinMs = 1000
	}
	if c.Reconnect.MaxMs == 0 {
		c.Reconnect.MaxMs = 60000
	}
	c.Squelch = DefaultSquelch().Merge(&c.Squelch)
	for i := range c.Feeds {
		if c.Feeds[i].Input.StallS == 0 {
			c.Feeds[i].Input.StallS = 10
		}
	}
	if c.ADSB != nil {
		if c.ADSB.Kind == "" {
			c.ADSB.Kind = "readsb_json"
		}
		if c.ADSB.PollMs == 0 {
			c.ADSB.PollMs = 1000
		}
	}
}

// FeedSquelch is the effective squelch of feed i.
func (c *Config) FeedSquelch(i int) Squelch { return c.Squelch.Merge(c.Feeds[i].Squelch) }

// Retention is the ring buffer retention.
func (c *Config) Retention() time.Duration { return time.Duration(c.RetentionH * float64(time.Hour)) }

// Validate checks the config.
func (c *Config) Validate() error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if !uuidRe.MatchString(c.ReceiverID) {
		bad("receiver_id must be the receiver's UUID (got %q)", c.ReceiverID)
	}
	u, err := url.Parse(c.IngestURL)
	if err != nil || u.Scheme != "wss" || u.Host == "" {
		bad("ingest_url must be a wss:// URL (got %q)", c.IngestURL)
	}
	if c.Encoding != "cbor" && c.Encoding != "json" {
		bad("encoding must be cbor or json")
	}
	if c.TLS.DevPKI {
		if c.TLS.Cert != "" || c.TLS.Key != "" || c.TLS.CA != "" {
			bad("tls: dev_pki excludes cert/key/ca")
		}
		if _, ok := devpki.Receivers[c.Site]; !ok {
			bad("tls: dev_pki needs a dev site (one of the devpki receivers), got %q", c.Site)
		}
		if u != nil && !localHosts[u.Hostname()] {
			bad("tls: dev_pki is for local ingest only, not %q", u.Hostname())
		}
	} else if c.TLS.Cert == "" || c.TLS.Key == "" || c.TLS.CA == "" {
		bad("tls: cert, key and ca are required (or dev_pki for local development)")
	}
	if c.ClockSource != "gps" && c.ClockSource != "ntp" {
		bad("clock_source must be gps or ntp")
	}
	if c.RetentionH < 1 || c.RingMaxMB < 16 {
		bad("retention_h must be >= 1 and ring_max_mb >= 16")
	}
	if c.MaxClockDriftMs < 0 {
		bad("max_clock_drift_ms must be >= 0")
	}
	if c.Reconnect.MinMs <= 0 || c.Reconnect.MaxMs < c.Reconnect.MinMs {
		bad("reconnect: need 0 < min_ms <= max_ms")
	}
	if len(c.Feeds) == 0 {
		bad("at least one feed is required")
	}
	seen := map[string]bool{}
	for i, f := range c.Feeds {
		where := fmt.Sprintf("feeds[%d]", i)
		if !uuidRe.MatchString(f.ID) {
			bad("%s: id must be the feed UUID (got %q)", where, f.ID)
		}
		if seen[f.ID] {
			bad("%s: duplicate id %s", where, f.ID)
		}
		seen[f.ID] = true
		if f.FrequencyKHz < 108000 || f.FrequencyKHz > 137000 {
			bad("%s: frequency_khz %d is outside the VHF airband (108-137 MHz)", where, f.FrequencyKHz)
		}
		switch f.Input.Kind {
		case InputRTLFM, InputSoapy:
			if f.Input.Kind == InputSoapy && f.Input.Device == "" {
				bad("%s: soapy input needs device (e.g. driver=airspy)", where)
			}
		case InputTCP:
			if _, _, err := net.SplitHostPort(f.Input.Addr); err != nil {
				bad("%s: tcp input needs addr host:port", where)
			}
		case InputCommand:
			if len(f.Input.Command) == 0 {
				bad("%s: command input needs command", where)
			}
		default:
			bad("%s: input.kind must be rtl_fm, soapy, tcp or command", where)
		}
		if err := validSquelch(c.FeedSquelch(i)); err != nil {
			bad("%s: squelch: %v", where, err)
		}
	}
	if err := validSquelch(c.Squelch); err != nil {
		bad("squelch: %v", err)
	}
	if c.ADSB != nil {
		if c.ADSB.Kind != "readsb_json" {
			bad("adsb.kind must be readsb_json")
		}
		if (c.ADSB.URL == "") == (c.ADSB.File == "") {
			bad("adsb: set exactly one of url or file")
		}
		if c.ADSB.PollMs < 100 {
			bad("adsb.poll_ms must be >= 100")
		}
	}
	return errors.Join(errs...)
}

func validSquelch(s Squelch) error {
	switch {
	case s.CloseAboveNoiseDB <= 0 || s.OpenAboveNoiseDB <= s.CloseAboveNoiseDB:
		return errors.New("need 0 < close_above_noise_db < open_above_noise_db (hysteresis)")
	case s.HangMs < 0 || s.HangMs > 5000:
		return errors.New("hang_ms must be 0-5000")
	case s.StuckAfterS < 1:
		return errors.New("stuck_after_s must be >= 1")
	case s.ResquelchStepDB <= 0 || s.MaxOffsetDB < s.ResquelchStepDB:
		return errors.New("need 0 < resquelch_step_db <= max_offset_db")
	case s.PreRollMs < 0 || s.PreRollMs > 500 || s.AttackFrames < 1:
		return errors.New("pre_roll_ms must be 0-500 and attack_frames >= 1")
	}
	return nil
}

// ClientTLS builds the mTLS client configuration.
func (c *Config) ClientTLS() (*tls.Config, error) {
	var cfg *tls.Config
	if c.TLS.DevPKI {
		cfg = devpki.ClientTLS(c.Site)
	} else {
		cert, err := tls.LoadX509KeyPair(c.TLS.Cert, c.TLS.Key)
		if err != nil {
			return nil, fmt.Errorf("tls: %w", err)
		}
		caPEM, err := os.ReadFile(c.TLS.CA)
		if err != nil {
			return nil, fmt.Errorf("tls: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, errors.New("tls: no certificates in ca file")
		}
		cfg = &tls.Config{Certificates: []tls.Certificate{cert}, RootCAs: pool, MinVersion: tls.VersionTLS13}
	}
	if c.TLS.ServerName != "" {
		cfg.ServerName = c.TLS.ServerName
	}
	return cfg, nil
}

// EdgeURL is the ingest URL with the encoding query.
func (c *Config) EdgeURL() string {
	u, _ := url.Parse(c.IngestURL)
	q := u.Query()
	q.Set("enc", c.Encoding)
	u.RawQuery = q.Encode()
	return u.String()
}

// FeedByID returns the index of a feed, or -1.
func (c *Config) FeedByID(id string) int {
	for i, f := range c.Feeds {
		if strings.EqualFold(f.ID, id) {
			return i
		}
	}
	return -1
}

// Package proto encodes and decodes the edge-to-cloud protocol (contracts/edge-protocol.md).
//
// Binary encoding: 1 type byte followed by a CBOR map. Dev JSON encoding: a text frame
// {"type": "<name>", "body": {...}} with byte strings in base64.
package proto

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/fxamacker/cbor/v2"
)

// Type is the frame type byte.
type Type byte

const (
	TypeHello         Type = 0x01
	TypeCarrierOpen   Type = 0x02
	TypeAudio         Type = 0x03
	TypeCarrierClose  Type = 0x04
	TypeHealth        Type = 0x05
	TypeADSB          Type = 0x06
	TypeBackfillOffer Type = 0x07
	TypeBackfillDone  Type = 0x08

	TypeWelcome         Type = 0x81
	TypeAck             Type = 0x82
	TypeBackfillRequest Type = 0x83
	TypeCommand         Type = 0x84
)

// MaxADSBPerFrame is the largest batch an adsb frame may carry.
const MaxADSBPerFrame = 500

// Carrier close reasons.
const (
	CloseSquelch         = "squelch"
	CloseForcedResquelch = "forced_resquelch"
	CloseCommand         = "command"
)

// Command names (cloud -> edge).
const (
	CommandResquelch   = "resquelch"
	CommandRestartFeed = "restart_feed"
	CommandSetSquelch  = "set_squelch"
	CommandReboot      = "reboot"
)

// Encoding selects the wire format.
type Encoding int

const (
	CBOR Encoding = iota // production: binary frames
	JSON                 // dev: text frames (?enc=json)
)

// ParseEncoding maps the ?enc= query value to an Encoding.
func ParseEncoding(s string) (Encoding, error) {
	switch s {
	case "", "cbor":
		return CBOR, nil
	case "json":
		return JSON, nil
	}
	return CBOR, fmt.Errorf("unknown encoding %q", s)
}

func (e Encoding) String() string {
	if e == JSON {
		return "json"
	}
	return "cbor"
}

// Frame is any protocol message.
type Frame interface{ FrameType() Type }

// ---- edge -> cloud

type HelloFeed struct {
	FeedID       string `json:"feed_id"`
	FrequencyKHz int    `json:"frequency_khz"`
}

type Hello struct {
	ReceiverID    string      `json:"receiver_id"`
	FWVersion     string      `json:"fw_version"`
	Feeds         []HelloFeed `json:"feeds"`
	ClockSource   string      `json:"clock_source"` // gps | ntp
	ClockOffsetMs int64       `json:"clock_offset_ms"`
}

type CarrierOpen struct {
	FeedID   string  `json:"feed_id"`
	TsMs     int64   `json:"ts_ms"`
	RSSIDBFS float64 `json:"rssi_dbfs"`
	TraceID  string  `json:"trace_id,omitempty"` // 32 lowercase hex, one per transmission
}

type Audio struct {
	FeedID    string `json:"feed_id"`
	Seq       uint32 `json:"seq"`
	StartTsMs int64  `json:"start_ts_ms"`
	Opus      []byte `json:"opus"`
}

type CarrierClose struct {
	FeedID string `json:"feed_id"`
	TsMs   int64  `json:"ts_ms"`
	Reason string `json:"reason,omitempty"`
}

type HealthFeed struct {
	FeedID          string  `json:"feed_id"`
	SNRDB           float64 `json:"snr_db"`
	SquelchDuty     float64 `json:"squelch_duty"`
	NoiseFloorDBFS  float64 `json:"noise_floor_dbfs"`
	StuckSquelch    bool    `json:"stuck_squelch"`
	SquelchOffsetDB float64 `json:"squelch_offset_db"`
}

type Health struct {
	Feeds         []HealthFeed `json:"feeds"`
	CPUTempC      float64      `json:"cpu_temp_c"`
	DiskFreeMB    int64        `json:"disk_free_mb"`
	UptimeS       int64        `json:"uptime_s"`
	ClockOffsetMs int64        `json:"clock_offset_ms"`
}

type ADSBMessage struct {
	Icao24   string   `json:"icao24"`
	TsMs     int64    `json:"ts_ms"`
	Lat      float64  `json:"lat"`
	Lon      float64  `json:"lon"`
	AltFt    *int     `json:"alt_ft,omitempty"`
	GsKt     *float64 `json:"gs_kt,omitempty"`
	TrackDeg *float64 `json:"track_deg,omitempty"`
	VrateFpm *int     `json:"vrate_fpm,omitempty"`
	Squawk   *string  `json:"squawk,omitempty"`
	Callsign *string  `json:"callsign,omitempty"`
	OnGround bool     `json:"on_ground"`
}

type ADSB struct {
	Messages []ADSBMessage `json:"messages"`
}

type BackfillRange struct {
	FeedID string `json:"feed_id"`
	FromMs int64  `json:"from_ms"`
	ToMs   int64  `json:"to_ms"`
}

type BackfillOffer struct {
	Ranges []BackfillRange `json:"ranges"`
}

type BackfillDone struct {
	UploadID string `json:"upload_id"`
	FeedID   string `json:"feed_id"`
	FromMs   int64  `json:"from_ms"`
	ToMs     int64  `json:"to_ms"`
	Bytes    int64  `json:"bytes"`
	SHA256   string `json:"sha256"`
}

// ---- cloud -> edge

type FeedSquelch struct {
	FeedID            string  `json:"feed_id"`
	OpenAboveNoiseDB  float64 `json:"open_above_noise_db"`
	CloseAboveNoiseDB float64 `json:"close_above_noise_db"`
	HangMs            int     `json:"hang_ms"`
}

type WelcomeConfig struct {
	Feeds               []FeedSquelch `json:"feeds,omitempty"`
	ADSBBatchIntervalMs int           `json:"adsb_batch_interval_ms"`
}

type Welcome struct {
	ServerTimeMs int64         `json:"server_time_ms"`
	Config       WelcomeConfig `json:"config"`
}

type Ack struct {
	FeedID     string `json:"feed_id"`
	ThroughSeq uint32 `json:"through_seq"`
}

type BackfillRequest struct {
	UploadID string `json:"upload_id"`
	FeedID   string `json:"feed_id"`
	FromMs   int64  `json:"from_ms"`
	ToMs     int64  `json:"to_ms"`
	PutURL   string `json:"put_url"`
}

type Command struct {
	Name   string         `json:"name"`
	FeedID string         `json:"feed_id,omitempty"`
	Args   map[string]any `json:"args,omitempty"`
}

func (Hello) FrameType() Type           { return TypeHello }
func (CarrierOpen) FrameType() Type     { return TypeCarrierOpen }
func (Audio) FrameType() Type           { return TypeAudio }
func (CarrierClose) FrameType() Type    { return TypeCarrierClose }
func (Health) FrameType() Type          { return TypeHealth }
func (ADSB) FrameType() Type            { return TypeADSB }
func (BackfillOffer) FrameType() Type   { return TypeBackfillOffer }
func (BackfillDone) FrameType() Type    { return TypeBackfillDone }
func (Welcome) FrameType() Type         { return TypeWelcome }
func (Ack) FrameType() Type             { return TypeAck }
func (BackfillRequest) FrameType() Type { return TypeBackfillRequest }
func (Command) FrameType() Type         { return TypeCommand }

var names = map[Type]string{
	TypeHello: "hello", TypeCarrierOpen: "carrier_open", TypeAudio: "audio", TypeCarrierClose: "carrier_close",
	TypeHealth: "health", TypeADSB: "adsb", TypeBackfillOffer: "backfill_offer", TypeBackfillDone: "backfill_done",
	TypeWelcome: "welcome", TypeAck: "ack", TypeBackfillRequest: "backfill_request", TypeCommand: "command",
}

var byName = func() map[string]Type {
	m := make(map[string]Type, len(names))
	for t, n := range names {
		m[n] = t
	}
	return m
}()

// Name is the frame name used in the contract and in JSON encoding.
func (t Type) Name() string {
	if n, ok := names[t]; ok {
		return n
	}
	return fmt.Sprintf("unknown(0x%02x)", byte(t))
}

// FromEdge reports whether the frame type is sent by the edge.
func (t Type) FromEdge() bool { return t < 0x80 }

func newFrame(t Type) (Frame, error) {
	switch t {
	case TypeHello:
		return &Hello{}, nil
	case TypeCarrierOpen:
		return &CarrierOpen{}, nil
	case TypeAudio:
		return &Audio{}, nil
	case TypeCarrierClose:
		return &CarrierClose{}, nil
	case TypeHealth:
		return &Health{}, nil
	case TypeADSB:
		return &ADSB{}, nil
	case TypeBackfillOffer:
		return &BackfillOffer{}, nil
	case TypeBackfillDone:
		return &BackfillDone{}, nil
	case TypeWelcome:
		return &Welcome{}, nil
	case TypeAck:
		return &Ack{}, nil
	case TypeBackfillRequest:
		return &BackfillRequest{}, nil
	case TypeCommand:
		return &Command{}, nil
	}
	return nil, fmt.Errorf("%w: 0x%02x", ErrUnknownType, byte(t))
}

// ErrUnknownType is returned when decoding a frame type this package does not know.
var ErrUnknownType = errors.New("unknown frame type")

var (
	encMode = func() cbor.EncMode {
		m, err := cbor.CoreDetEncOptions().EncMode() // deterministic, so frames are byte-stable in tests
		if err != nil {
			panic(err)
		}
		return m
	}()
	decMode = func() cbor.DecMode {
		m, err := cbor.DecOptions{MaxArrayElements: 65536, MaxMapPairs: 65536}.DecMode()
		if err != nil {
			panic(err)
		}
		return m
	}()
)

type jsonEnvelope struct {
	Type string          `json:"type"`
	Body json.RawMessage `json:"body"`
}

// Encode serialises a frame. text reports whether it must be sent as a WebSocket text frame.
func Encode(f Frame, enc Encoding) (data []byte, text bool, err error) {
	n := -1
	switch a := f.(type) {
	case ADSB:
		n = len(a.Messages)
	case *ADSB:
		n = len(a.Messages)
	}
	if n > MaxADSBPerFrame {
		return nil, false, fmt.Errorf("adsb frame carries %d messages, max %d", n, MaxADSBPerFrame)
	}
	if enc == JSON {
		body, err := json.Marshal(f)
		if err != nil {
			return nil, false, err
		}
		data, err = json.Marshal(jsonEnvelope{Type: f.FrameType().Name(), Body: body})
		return data, true, err
	}
	body, err := encMode.Marshal(f)
	if err != nil {
		return nil, false, err
	}
	return append([]byte{byte(f.FrameType())}, body...), false, nil
}

// Decode parses one WebSocket message. It returns a pointer frame (e.g. *Audio).
func Decode(data []byte, text bool) (Frame, error) {
	if text {
		var env jsonEnvelope
		if err := json.Unmarshal(data, &env); err != nil {
			return nil, fmt.Errorf("json frame: %w", err)
		}
		t, ok := byName[env.Type]
		if !ok {
			return nil, fmt.Errorf("%w: %q", ErrUnknownType, env.Type)
		}
		f, err := newFrame(t)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(env.Body, f); err != nil {
			return nil, fmt.Errorf("%s body: %w", env.Type, err)
		}
		return f, nil
	}
	if len(data) < 1 {
		return nil, errors.New("empty frame")
	}
	f, err := newFrame(Type(data[0]))
	if err != nil {
		return nil, err
	}
	if err := decMode.Unmarshal(data[1:], f); err != nil {
		return nil, fmt.Errorf("%s body: %w", Type(data[0]).Name(), err)
	}
	return f, nil
}

package proto

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func ptr[T any](v T) *T { return &v }

func sampleFrames() []Frame {
	return []Frame{
		Hello{ReceiverID: "r1", FWVersion: "edge/1.0", Feeds: []HelloFeed{{FeedID: "f1", FrequencyKHz: 120500}}, ClockSource: "gps", ClockOffsetMs: 2},
		CarrierOpen{FeedID: "f1", TsMs: 1765298052120, RSSIDBFS: -61.5},
		Audio{FeedID: "f1", Seq: 4294967295, StartTsMs: 1765298052120, Opus: []byte{0xfc, 0x01, 0x02, 0x00}},
		CarrierClose{FeedID: "f1", TsMs: 1765298054900, Reason: CloseForcedResquelch},
		Health{Feeds: []HealthFeed{{FeedID: "f1", SNRDB: 18, SquelchDuty: 1, NoiseFloorDBFS: -95, StuckSquelch: true, SquelchOffsetDB: 3}}, CPUTempC: 48.5, DiskFreeMB: 20480, UptimeS: 3600, ClockOffsetMs: 2},
		ADSB{Messages: []ADSBMessage{{Icao24: "a4c2f1", TsMs: 1, Lat: 37.6, Lon: -122.3, AltFt: ptr(1200), GsKt: ptr(140.5), Squawk: ptr("7700"), Callsign: ptr("UAL574")}, {Icao24: "a0b1c2", TsMs: 1, Lat: 37.6, Lon: -122.3, OnGround: true}}},
		BackfillOffer{Ranges: []BackfillRange{{FeedID: "f1", FromMs: 10, ToMs: 20}}},
		BackfillDone{UploadID: "u1", FeedID: "f1", FromMs: 10, ToMs: 20, Bytes: 4096, SHA256: strings.Repeat("ab", 32)},
		Welcome{ServerTimeMs: 99, Config: WelcomeConfig{ADSBBatchIntervalMs: 1000, Feeds: []FeedSquelch{{FeedID: "f1", OpenAboveNoiseDB: 8, CloseAboveNoiseDB: 5, HangMs: 300}}}},
		Ack{FeedID: "f1", ThroughSeq: 7},
		BackfillRequest{UploadID: "u1", FeedID: "f1", FromMs: 10, ToMs: 20, PutURL: "https://x/upload/u1"},
		Command{Name: CommandResquelch, FeedID: "f1"},
	}
}

// deref turns the pointer returned by Decode back into a value for comparison.
func deref(f Frame) Frame { return reflect.ValueOf(f).Elem().Interface().(Frame) }

func TestRoundTripBothEncodings(t *testing.T) {
	for _, enc := range []Encoding{CBOR, JSON} {
		for _, f := range sampleFrames() {
			data, text, err := Encode(f, enc)
			if err != nil {
				t.Fatalf("%s %s: %v", enc, f.FrameType().Name(), err)
			}
			if text != (enc == JSON) {
				t.Fatalf("%s: text=%v", enc, text)
			}
			got, err := Decode(data, text)
			if err != nil {
				t.Fatalf("%s %s decode: %v", enc, f.FrameType().Name(), err)
			}
			if !reflect.DeepEqual(deref(got), f) {
				t.Fatalf("%s %s: round trip mismatch\n got %#v\nwant %#v", enc, f.FrameType().Name(), deref(got), f)
			}
		}
	}
}

func TestBinaryLayout(t *testing.T) {
	data, _, err := Encode(Ack{FeedID: "f", ThroughSeq: 1}, CBOR)
	if err != nil {
		t.Fatal(err)
	}
	if data[0] != 0x82 {
		t.Fatalf("type byte = 0x%02x", data[0])
	}
	// Deterministic CBOR: map(2) with keys sorted length-first ("feed_id" before "through_seq").
	want := []byte{0x82, 0xa2, 0x67, 'f', 'e', 'e', 'd', '_', 'i', 'd', 0x61, 'f', 0x6b, 't', 'h', 'r', 'o', 'u', 'g', 'h', '_', 's', 'e', 'q', 0x01}
	if !bytes.Equal(data, want) {
		t.Fatalf("ack bytes\n got % x\nwant % x", data, want)
	}
}

func TestOpusIsAByteString(t *testing.T) {
	data, _, _ := Encode(Audio{FeedID: "f", Opus: []byte{1, 2, 3}}, CBOR)
	if !bytes.Contains(data, []byte{0x64, 'o', 'p', 'u', 's', 0x43, 1, 2, 3}) {
		t.Fatalf("opus not encoded as CBOR byte string: % x", data)
	}
	js, _, _ := Encode(Audio{FeedID: "f", Opus: []byte{1, 2, 3}}, JSON)
	if !bytes.Contains(js, []byte(`"opus":"AQID"`)) || !bytes.HasPrefix(js, []byte(`{"type":"audio","body":`)) {
		t.Fatalf("json audio frame: %s", js)
	}
}

func TestADSBBatchLimit(t *testing.T) {
	if _, _, err := Encode(ADSB{Messages: make([]ADSBMessage, MaxADSBPerFrame+1)}, CBOR); err == nil {
		t.Fatal("expected error for oversized adsb batch")
	}
}

func TestUnknownType(t *testing.T) {
	if _, err := Decode([]byte{0x42, 0xa0}, false); !errors.Is(err, ErrUnknownType) {
		t.Fatalf("binary: %v", err)
	}
	if _, err := Decode([]byte(`{"type":"nope","body":{}}`), true); !errors.Is(err, ErrUnknownType) {
		t.Fatalf("json: %v", err)
	}
}

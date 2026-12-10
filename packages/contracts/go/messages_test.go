package contracts

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const examplesDir = "../../../contracts/examples"

// decodeStrict fails on any JSON field the generated struct does not declare, so a schema
// field missing from the Go bindings is caught here.
func decodeStrict(t *testing.T, data []byte, into any) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		t.Fatalf("decode into %T: %v", into, err)
	}
}

func readExamples(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no examples in %s: %v", dir, err)
	}
	out := map[string][]byte{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out[strings.TrimSuffix(filepath.Base(f), ".json")] = b
	}
	return out
}

func TestServerExamplesDecode(t *testing.T) {
	for name, data := range readExamples(t, examplesDir) {
		t.Run(name, func(t *testing.T) {
			msg, err := DecodeWsServerMessage(data)
			if err != nil {
				t.Fatal(err)
			}
			decodeStrict(t, data, msg)
		})
	}
}

func TestClientExamplesDecode(t *testing.T) {
	for name, data := range readExamples(t, filepath.Join(examplesDir, "client")) {
		t.Run(name, func(t *testing.T) {
			msg, err := DecodeWsClientMessage(data)
			if err != nil {
				t.Fatal(err)
			}
			decodeStrict(t, data, msg)
		})
	}
}

func TestTopicExamplesDecode(t *testing.T) {
	examples := readExamples(t, filepath.Join(examplesDir, "topics"))
	for topic, newPayload := range TopicPayloads {
		data, ok := examples[topic]
		if !ok {
			t.Errorf("topic %q has no example", topic)
			continue
		}
		t.Run(topic, func(t *testing.T) { decodeStrict(t, data, newPayload()) })
	}
}

func TestHighlightNullRoundTrip(t *testing.T) {
	// icao24 is required-but-nullable: a "no anchor" highlight must serialise an explicit null.
	b, err := json.Marshal(WsHighlight{Type: "highlight", TransmissionID: "t", FeedID: "f", Score: 0.4, State: "ended"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b, []byte(`"icao24":null`)) {
		t.Fatalf("expected explicit null icao24, got %s", b)
	}
}

func TestUnknownServerMessageType(t *testing.T) {
	_, err := DecodeWsServerMessage([]byte(`{"type":"from_the_future"}`))
	if !errors.Is(err, ErrUnknownMessageType) {
		t.Fatalf("want ErrUnknownMessageType, got %v", err)
	}
}

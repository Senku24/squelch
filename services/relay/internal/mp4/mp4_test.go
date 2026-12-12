package mp4

import (
	"bytes"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/squelch/squelch/packages/edgekit/opus"
)

func opusTrack() Track {
	return Track{Codec: Opus, Timescale: 48000, SampleRate: 48000, Channels: 1, InputSampleRate: 16000, PreSkip: 312}
}

func aacTrack() Track {
	return Track{Codec: AAC, Timescale: 16000, SampleRate: 16000, Channels: 1,
		AudioSpecificConfig: []byte{0x14, 0x08}, MaxBitrate: 48000, AvgBitrate: 32000}
}

func mustInit(t *testing.T, tr Track) []Box {
	t.Helper()
	b, err := Init(tr)
	if err != nil {
		t.Fatal(err)
	}
	boxes, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	return boxes
}

func TestOpusInit(t *testing.T) {
	boxes := mustInit(t, opusTrack())
	if len(boxes) != 2 || boxes[0].Type != "ftyp" || boxes[1].Type != "moov" {
		t.Fatalf("top level %v", boxes)
	}
	mdhd, ok := Find(boxes, "moov", "trak", "mdia", "mdhd")
	if !ok || binary.BigEndian.Uint32(mdhd.Payload[12:]) != 48000 {
		t.Fatal("mdhd timescale")
	}
	hdlr, _ := Find(boxes, "moov", "trak", "mdia", "hdlr")
	if string(hdlr.Payload[8:12]) != "soun" {
		t.Fatal("hdlr")
	}
	entry, ok := Find(boxes, "moov", "trak", "mdia", "minf", "stbl", "stsd", "Opus")
	if !ok {
		t.Fatal("no Opus sample entry")
	}
	if ch := binary.BigEndian.Uint16(entry.Payload[16:]); ch != 1 {
		t.Fatalf("channels %d", ch)
	}
	if rate := binary.BigEndian.Uint32(entry.Payload[24:]) >> 16; rate != 48000 {
		t.Fatalf("samplerate %d", rate)
	}
	dops, ok := Find(boxes, "moov", "trak", "mdia", "minf", "stbl", "stsd", "Opus", "dOps")
	if !ok || len(dops.Payload) != 11 {
		t.Fatalf("dOps %v", dops.Payload)
	}
	if dops.Payload[0] != 0 || dops.Payload[1] != 1 || binary.BigEndian.Uint16(dops.Payload[2:]) != 312 ||
		binary.BigEndian.Uint32(dops.Payload[4:]) != 16000 || dops.Payload[10] != 0 {
		t.Fatalf("dOps fields %x", dops.Payload)
	}
	if _, ok := Find(boxes, "moov", "mvex", "trex"); !ok {
		t.Fatal("no trex")
	}
}

func TestAACInit(t *testing.T) {
	boxes := mustInit(t, aacTrack())
	esds, ok := Find(boxes, "moov", "trak", "mdia", "minf", "stbl", "stsd", "mp4a", "esds")
	if !ok {
		t.Fatal("no esds")
	}
	d := esds.Payload[4:] // full box header
	if d[0] != 0x03 || int(d[1]) != len(d)-2 {
		t.Fatalf("ES_Descriptor %x", d)
	}
	i := bytes.IndexByte(d, 0x04)
	if i < 0 || d[i+2] != 0x40 || d[i+3]>>2 != 0x05 {
		t.Fatalf("DecoderConfigDescriptor %x", d)
	}
	if !bytes.Contains(d, []byte{0x05, 0x02, 0x14, 0x08}) {
		t.Fatalf("AudioSpecificConfig missing: %x", d)
	}
	if _, err := Init(Track{Codec: AAC, Timescale: 16000, SampleRate: 16000}); err == nil {
		t.Fatal("AAC without ASC accepted")
	}
}

func TestFragmentRoundTrip(t *testing.T) {
	samples := [][]byte{{1, 2, 3}, {4}, {5, 6, 7, 8, 9}}
	b := Fragment(42, 123456789012, 960, samples)
	frags, err := ParseFragments(append(b, Fragment(43, 123456789012+3*960, 960, samples[:1])...))
	if err != nil {
		t.Fatal(err)
	}
	if len(frags) != 2 {
		t.Fatalf("%d fragments", len(frags))
	}
	f := frags[0]
	if f.Seq != 42 || f.BaseTime != 123456789012 || f.SampleDur != 960 || len(f.Samples) != 3 {
		t.Fatalf("%+v", f)
	}
	for i := range samples {
		if !bytes.Equal(f.Samples[i], samples[i]) {
			t.Fatalf("sample %d", i)
		}
	}
	if frags[1].Seq != 43 || frags[1].BaseTime != 123456789012+3*960 {
		t.Fatalf("%+v", frags[1])
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	if _, err := Parse([]byte{0, 0, 0, 99, 'm', 'o', 'o', 'f'}); err == nil {
		t.Fatal("oversized box accepted")
	}
	if _, err := ParseFragments(Fragment(1, 0, 960, [][]byte{{1}})[:20]); err == nil {
		t.Fatal("truncated fragment accepted")
	}
}

// TestFFmpegDecodes checks a real decoder accepts what we write (skipped without ffmpeg).
func TestFFmpegDecodes(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	enc, err := opus.NewEncoder()
	if err != nil {
		t.Skip("libopus unavailable:", err)
	}
	defer enc.Close()
	init, _ := Init(opusTrack())
	file := append([]byte{}, init...)
	pcm := make([]int16, opus.FrameSamples)
	for part := range 5 {
		var pkts [][]byte
		for range 20 {
			p, err := enc.Encode(pcm)
			if err != nil {
				t.Fatal(err)
			}
			pkts = append(pkts, p)
		}
		file = append(file, Fragment(uint32(part+1), uint64(part*20*960), 960, pkts)...)
	}
	path := filepath.Join(t.TempDir(), "seg.mp4")
	if err := os.WriteFile(path, file, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(ffmpeg, "-v", "error", "-i", path, "-f", "null", "-").CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "" {
		t.Fatalf("ffmpeg: %v: %s", err, out)
	}
}

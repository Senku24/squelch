package oggopus

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestReadFFmpegFile(t *testing.T) {
	f, err := os.Open("testdata/tone.opus") // 1 s, 16 kHz mono, 20 ms frames, made by ffmpeg/libopus
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	file, err := Read(f)
	if err != nil {
		t.Fatal(err)
	}
	if file.Head.Channels != 1 || file.Head.InputSampleRate != 16000 {
		t.Fatalf("head = %+v", file.Head)
	}
	if n := len(file.Packets); n < 50 || n > 52 {
		t.Fatalf("got %d packets, want ~50 for 1 s of 20 ms frames", n)
	}
}

func TestRoundTrip(t *testing.T) {
	src, _ := os.Open("testdata/tone.opus")
	defer src.Close()
	in, err := Read(src)
	if err != nil {
		t.Fatal(err)
	}
	data, err := Encode(in.Packets, 7, Head{Channels: 1, PreSkip: DefaultPreSkip, InputSampleRate: 16000})
	if err != nil {
		t.Fatal(err)
	}
	out, err := Read(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Packets) != len(in.Packets) {
		t.Fatalf("packets %d != %d", len(out.Packets), len(in.Packets))
	}
	for i := range in.Packets {
		if !bytes.Equal(in.Packets[i], out.Packets[i]) {
			t.Fatalf("packet %d differs", i)
		}
	}
	// A real decoder must accept what we write.
	if ffmpeg, err := exec.LookPath("ffmpeg"); err == nil {
		p := filepath.Join(t.TempDir(), "out.opus")
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if b, err := exec.Command(ffmpeg, "-v", "error", "-i", p, "-f", "null", "-").CombinedOutput(); err != nil || len(b) > 0 {
			t.Fatalf("ffmpeg rejected our Ogg Opus: %v %s", err, b)
		}
	}
}

func TestCorruptPageRejected(t *testing.T) {
	data, _ := Encode([][]byte{{0xfc, 0xff, 0xfe}}, 1, Head{Channels: 1})
	data[len(data)-1] ^= 0xff
	if _, err := Read(bytes.NewReader(data)); err == nil {
		t.Fatal("expected checksum error")
	}
}

func TestLargePacketLacing(t *testing.T) {
	big := bytes.Repeat([]byte{0x01}, 600) // spans 3 lacing values
	data, err := Encode([][]byte{big, {0x02}}, 1, Head{Channels: 1})
	if err != nil {
		t.Fatal(err)
	}
	out, err := Read(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Packets) != 2 || len(out.Packets[0]) != 600 {
		t.Fatalf("lacing broken: %d packets, first %d bytes", len(out.Packets), len(out.Packets[0]))
	}
}

package aacenc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

// adts builds one ADTS frame (AAC-LC, 16 kHz, mono, no CRC) around payload.
func adts(payload []byte) []byte {
	n := len(payload) + 7
	h := []byte{0xFF, 0xF1, 1<<6 | 8<<2, 1 << 6, 0, 0, 0xFC}
	h[3] |= byte(n >> 11 & 0x03)
	h[4] = byte(n >> 3)
	h[5] = byte(n&0x07)<<5 | 0x1F
	return append(h, payload...)
}

func TestReadADTS(t *testing.T) {
	stream := append(adts([]byte{1, 2, 3}), adts([]byte{4, 5})...)
	r := bufio.NewReader(bytes.NewReader(stream))
	for _, want := range [][]byte{{1, 2, 3}, {4, 5}} {
		got, err := ReadADTS(r)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%v %v", got, err)
		}
	}
	if _, err := ReadADTS(r); !errors.Is(err, io.EOF) {
		t.Fatalf("end: %v", err)
	}
	bad := adts([]byte{1})
	bad[2] = 1<<6 | 4<<2 // 44.1 kHz
	if _, err := ReadADTS(bufio.NewReader(bytes.NewReader(bad))); err == nil {
		t.Fatal("wrong sample rate accepted")
	}
	if _, err := ReadADTS(bufio.NewReader(bytes.NewReader([]byte{0, 1, 2, 3, 4, 5, 6}))); err == nil {
		t.Fatal("lost sync accepted")
	}
}

func TestLookupDisabled(t *testing.T) {
	for _, p := range []string{"", "off", "OFF", "/no/such/ffmpeg"} {
		if _, err := Lookup(p); !errors.Is(err, ErrNoFFmpeg) {
			t.Errorf("%q: %v", p, err)
		}
	}
}

// TestEncoder runs the real ffmpeg (skipped without it): 1 s of PCM gives ~16 frames promptly.
func TestEncoder(t *testing.T) {
	ffmpeg, err := Lookup("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	enc, err := Start(ctx, ffmpeg, 64, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	pcm := make([]byte, 0, 6400*2)
	for i := range 6400 {
		pcm = binary.LittleEndian.AppendUint16(pcm, uint16(int16((i%40)*500-10000)))
	}
	frames := 0
	timeout := time.After(5 * time.Second)
	for range 3 { // 1.2 s of input
		if !enc.Write(pcm) {
			t.Fatal("write refused")
		}
	}
	for frames < 15 {
		select {
		case f, ok := <-enc.Frames():
			if !ok {
				t.Fatalf("encoder exited after %d frames", frames)
			}
			if len(f) == 0 || len(f) > 1024 {
				t.Fatalf("frame %d bytes", len(f))
			}
			frames++
		case <-timeout:
			t.Fatalf("only %d frames within 5 s: output is not flushed per packet", frames)
		}
	}
}

package packager

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/squelch/squelch/packages/edgekit/livestream"
	"github.com/squelch/squelch/packages/edgekit/opus"
	"github.com/squelch/squelch/services/relay/internal/metrics"
	"github.com/squelch/squelch/services/relay/internal/mp4"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Set(ms int64)   { c.mu.Lock(); c.t = time.UnixMilli(ms); c.mu.Unlock() }

func TestFrameDuration(t *testing.T) {
	cases := []struct {
		pkt  []byte
		want time.Duration
	}{
		{nil, 0},
		{[]byte{9 << 3}, 20 * time.Millisecond},      // SILK WB 20 ms, one frame
		{[]byte{8 << 3}, 10 * time.Millisecond},      // SILK WB 10 ms
		{[]byte{9<<3 | 1}, 40 * time.Millisecond},    // two 20 ms frames
		{[]byte{31 << 3}, 20 * time.Millisecond},     // CELT FB 20 ms
		{[]byte{9<<3 | 3, 3}, 60 * time.Millisecond}, // code 3, three frames
		{[]byte{9<<3 | 3}, 0},                        // code 3 without count
		{[]byte{15 << 3}, 20 * time.Millisecond},     // hybrid FB 20 ms
	}
	for _, c := range cases {
		if got := FrameDuration(c.pkt); got != c.want {
			t.Errorf("%x: %s, want %s", c.pkt, got, c.want)
		}
	}
}

func TestOpusParts(t *testing.T) {
	shared, err := NewShared()
	if err != nil {
		t.Skip("libopus unavailable:", err)
	}
	enc, _ := opus.NewEncoder()
	defer enc.Close()
	m := metrics.New()
	clk := &fakeClock{}
	clk.Set(1_800_000_000_100)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f, err := New(ctx, "feed-1", Config{JitterMs: 200, Retention: 120 * time.Second}, shared, clk, m, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if f.AAC != nil {
		t.Fatal("AAC track without ffmpeg")
	}
	start := int64(1_800_000_002_000) // first segment boundary after now
	f.Record(livestream.Record{Kind: livestream.Open}, clk.Now())
	pcm := make([]int16, opus.FrameSamples)
	for i := range pcm {
		pcm[i] = int16(8000 * ((i / 8) % 2)) // loud square wave
	}
	var sent [][]byte
	for i := range 10 { // 200 ms of audio arriving in real time from start
		pkt, _ := enc.Encode(pcm)
		sent = append(sent, pkt)
		f.Record(livestream.Record{Kind: livestream.Audio, Seq: uint32(i), Payload: pkt}, time.UnixMilli(start+int64(i)*20))
	}
	f.Record(livestream.Record{Kind: livestream.Audio, Payload: []byte{9<<3 | 1}}, time.UnixMilli(start)) // 40 ms packet: dropped
	f.Record(livestream.Record{Kind: livestream.Close}, time.UnixMilli(start+200))

	clk.Set(start + 2000 + 200)
	f.Tick()
	first, last, ok := f.Opus.Range()
	if !ok || first != start/400 || last != start/400+4 {
		t.Fatalf("parts %d..%d (%v)", first, last, ok)
	}
	seg, ok := f.Opus.Segment(start / 2000)
	if !ok {
		t.Fatal("segment missing")
	}
	frags, err := mp4.ParseFragments(seg)
	if err != nil {
		t.Fatal(err)
	}
	// Frames land at arrival + 200 ms: slots 10..19 of part 0 hold the audio; the rest is silence.
	var samples [][]byte
	for i, fr := range frags {
		if fr.SampleDur != 960 || len(fr.Samples) != 20 || fr.BaseTime != uint64((start+int64(i)*400)*48) {
			t.Fatalf("fragment %d: %+v", i, fr)
		}
		samples = append(samples, fr.Samples...)
	}
	for i, s := range samples {
		isAudio := i >= 10 && i < 20
		if isAudio && string(s) != string(sent[i-10]) {
			t.Fatalf("slot %d is not the sent packet", i)
		}
		if !isAudio && string(s) != string(shared.Silence) {
			t.Fatalf("slot %d is not silence", i)
		}
	}
	if got := testutil.ToFloat64(m.SilenceFrames.WithLabelValues("feed-1")); got != 90 {
		t.Errorf("silence frames %v", got)
	}
	if got := testutil.ToFloat64(m.PartsPublished.WithLabelValues("feed-1", CodecOpus)); got != 5 {
		t.Errorf("parts published %v", got)
	}
	if got := testutil.ToFloat64(m.DroppedFrames.WithLabelValues("feed-1", "bad_packet")); got != 1 {
		t.Errorf("dropped %v", got)
	}

	// A frame whose slot is already published re-anchors and counts as late.
	f.Record(livestream.Record{Kind: livestream.Open}, clk.Now())
	f.Record(livestream.Record{Kind: livestream.Audio, Payload: sent[0]}, clk.Now())
	clk.Set(start + 4000 + 200)
	f.Tick()
	f.Record(livestream.Record{Kind: livestream.Audio, Payload: sent[1]}, clk.Now())
	if got := testutil.ToFloat64(m.LateFrames.WithLabelValues("feed-1")); got != 1 {
		t.Errorf("late frames %v", got)
	}
}

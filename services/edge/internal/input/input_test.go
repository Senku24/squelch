package input

import (
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/squelch/squelch/services/edge/internal/config"
)

func TestSDRCommandLines(t *testing.T) {
	g := 38.6
	f := config.Feed{FrequencyKHz: 120500, Input: config.Input{Kind: config.InputRTLFM, Device: "00000001", GainDB: &g, PPM: -2}}
	want := []string{"rtl_fm", "-d", "00000001", "-M", "am", "-f", "120500000", "-s", "16000", "-l", "0", "-E", "dc", "-g", "38.6", "-p", "-2", "-"}
	if got := RTLFMArgs(f); !reflect.DeepEqual(got, want) {
		t.Fatalf("rtl_fm: %v", got)
	}
	f.Input = config.Input{Kind: config.InputSoapy, Device: "driver=airspy"}
	if got := RXFMArgs(f); got[0] != "rx_fm" || got[2] != "driver=airspy" || got[len(got)-1] != "-" {
		t.Fatalf("rx_fm: %v", got)
	}
}

// A TCP source that sends 1.5 frames, then stalls: the reader must deliver one frame,
// detect the stall and reconnect.
func TestTCPFramesStallAndRestart(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var conns atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			conns.Add(1)
			b := make([]byte, frameBytes*3/2)
			for i := 0; i < len(b)/2; i++ {
				binary.LittleEndian.PutUint16(b[2*i:], uint16(i))
			}
			c.Write(b)
			go func() { io.Copy(io.Discard, c) }() // hold open, send nothing more
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var starts, frames, restarts atomic.Int32
	var first atomic.Value
	go Run(ctx, &tcp{addr: ln.Addr().String()}, 150*time.Millisecond, slog.New(slog.DiscardHandler), Handler{
		Start: func() { starts.Add(1) },
		Frame: func(pcm []int16) {
			if frames.Add(1) == 1 {
				first.Store(append([]int16(nil), pcm...))
			}
		},
		Restart: func(err error) {
			if err != errStalled {
				t.Errorf("restart reason %v", err)
			}
			restarts.Add(1)
		},
	}, nil)
	deadline := time.Now().Add(5 * time.Second)
	for conns.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if conns.Load() < 2 || restarts.Load() < 1 || starts.Load() < 2 {
		t.Fatalf("conns %d restarts %d starts %d", conns.Load(), restarts.Load(), starts.Load())
	}
	pcm := first.Load().([]int16)
	if len(pcm) != FrameSamples || pcm[5] != 5 || pcm[319] != 319 {
		t.Fatalf("frame content %v...", pcm[:6])
	}
}

func TestCommandSourceEndsAndRestarts(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var frames, restarts atomic.Int32
	src := &command{argv: []string{"sh", "-c", "head -c 6400 /dev/zero"}} // 10 frames, then exit
	go Run(ctx, src, time.Second, slog.New(slog.DiscardHandler), Handler{
		Frame:   func([]int16) { frames.Add(1) },
		Restart: func(error) { restarts.Add(1) },
	}, nil)
	deadline := time.Now().Add(5 * time.Second)
	for restarts.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if frames.Load() < 10 || restarts.Load() < 1 {
		t.Fatalf("frames %d restarts %d", frames.Load(), restarts.Load())
	}
}

// Package aacenc runs the AAC-LC fallback encoder: one long-lived ffmpeg process per feed that
// turns 16 kHz mono s16le PCM into ADTS, which this package splits into raw AAC frames.
package aacenc

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"strings"
	"sync"
)

const (
	SampleRate   = 16000
	FrameSamples = 1024
	Bitrate      = 32000
	// Priming is the encoder delay of ffmpeg's native AAC encoder (initial_padding): output
	// frame k starts at input sample k*1024 - Priming.
	Priming = 1024
)

// AudioSpecificConfig for AAC-LC, 16 kHz (index 8), mono.
var AudioSpecificConfig = []byte{0x14, 0x08}

// ErrNoFFmpeg is returned when the ffmpeg binary cannot be found.
var ErrNoFFmpeg = errors.New("aacenc: ffmpeg not found")

// Lookup resolves the ffmpeg binary ("" or "off" disables the fallback).
func Lookup(path string) (string, error) {
	if path == "" || strings.EqualFold(path, "off") {
		return "", ErrNoFFmpeg
	}
	p, err := exec.LookPath(path)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrNoFFmpeg, err)
	}
	return p, nil
}

// Args is the ffmpeg command line (contracts: AAC-LC 16 kHz mono 32 kbps, flushed per packet).
func Args() []string {
	return []string{
		"-hide_banner", "-loglevel", "error",
		"-f", "s16le", "-ar", "16000", "-ac", "1", "-probesize", "32", "-analyzeduration", "0", "-i", "pipe:0",
		"-c:a", "aac", "-b:a", "32k", "-ar", "16000", "-ac", "1",
		"-f", "adts", "-flush_packets", "1", "pipe:1",
	}
}

// Encoder is one running ffmpeg process.
type Encoder struct {
	cmd    *exec.Cmd
	in     chan []byte
	frames chan []byte
	cancel context.CancelFunc
	once   sync.Once
	done   chan struct{}
	err    error
}

// Start launches ffmpeg. queue is how many PCM chunks may wait for ffmpeg's stdin.
func Start(ctx context.Context, ffmpeg string, queue int, log *slog.Logger) (*Encoder, error) {
	ctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(ctx, ffmpeg, Args()...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	var stderr strings.Builder
	cmd.Stderr = &limitedWriter{w: &stderr, n: 4096}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	e := &Encoder{cmd: cmd, in: make(chan []byte, queue), frames: make(chan []byte, 64), cancel: cancel, done: make(chan struct{})}
	go func() { // writer
		defer func() { _ = stdin.Close() }()
		for {
			select {
			case b := <-e.in:
				if _, err := stdin.Write(b); err != nil {
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() { // reader
		defer close(e.frames)
		r := bufio.NewReaderSize(stdout, 16<<10)
		for {
			f, err := ReadADTS(r)
			if err != nil {
				if !errors.Is(err, io.EOF) && ctx.Err() == nil {
					log.Warn("aac encoder output", "component", "relay", "err", err)
				}
				cancel()
				break
			}
			select {
			case e.frames <- f:
			case <-ctx.Done():
			}
		}
		e.err = cmd.Wait()
		if msg := strings.TrimSpace(stderr.String()); msg != "" && ctx.Err() == nil {
			log.Warn("ffmpeg stderr", "component", "relay", "stderr", msg)
		}
		close(e.done)
	}()
	return e, nil
}

// Write queues one PCM chunk (s16le). It returns false if the queue is full or the process ended.
func (e *Encoder) Write(pcm []byte) bool {
	select {
	case <-e.done:
		return false
	default:
	}
	select {
	case e.in <- pcm:
		return true
	default:
		return false
	}
}

// Frames yields raw AAC frames (ADTS headers removed) in order; it closes when ffmpeg exits.
func (e *Encoder) Frames() <-chan []byte { return e.frames }

// Close stops the process.
func (e *Encoder) Close() { e.once.Do(e.cancel) }

// ReadADTS reads one ADTS frame and returns its raw AAC payload. It checks the stream is
// AAC-LC, 16 kHz, mono with one raw data block per frame.
func ReadADTS(r *bufio.Reader) ([]byte, error) {
	var h [7]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, fmt.Errorf("aacenc: truncated ADTS header")
		}
		return nil, err
	}
	if h[0] != 0xFF || h[1]&0xF6 != 0xF0 {
		return nil, fmt.Errorf("aacenc: lost ADTS sync (%x %x)", h[0], h[1])
	}
	protectionAbsent := h[1]&0x01 == 1
	profile := h[2] >> 6
	freqIdx := (h[2] >> 2) & 0x0F
	chanCfg := (h[2]&0x01)<<2 | h[3]>>6
	frameLen := int(h[3]&0x03)<<11 | int(h[4])<<3 | int(h[5])>>5
	blocks := h[6] & 0x03
	if profile != 1 || freqIdx != 8 || chanCfg != 1 || blocks != 0 {
		return nil, fmt.Errorf("aacenc: unexpected ADTS stream (profile %d, freq %d, ch %d, blocks %d)", profile, freqIdx, chanCfg, blocks+1)
	}
	hdr := 7
	if !protectionAbsent {
		hdr = 9
		if _, err := r.Discard(2); err != nil {
			return nil, err
		}
	}
	if frameLen < hdr {
		return nil, fmt.Errorf("aacenc: ADTS frame length %d", frameLen)
	}
	payload := make([]byte, frameLen-hdr)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, fmt.Errorf("aacenc: truncated ADTS frame: %w", err)
	}
	return payload, nil
}

type limitedWriter struct {
	w io.Writer
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n > 0 {
		k := min(len(p), l.n)
		_, _ = l.w.Write(p[:k])
		l.n -= k
	}
	return len(p), nil
}

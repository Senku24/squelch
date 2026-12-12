// Package input reads 16 kHz mono s16le PCM for one feed from an SDR process (rtl_fm, or rx_fm
// for SoapySDR devices such as Airspy), any command, or a TCP stream (the simulator's raw mode).
// One process per channel. Sources that end or stall are restarted with backoff.
package input

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/squelch/squelch/services/edge/internal/config"
)

const (
	// FrameSamples is 20 ms at 16 kHz.
	FrameSamples = 320
	frameBytes   = FrameSamples * 2
)

// Source opens a PCM stream.
type Source interface {
	Open(ctx context.Context) (io.ReadCloser, error)
	String() string
}

// New builds the source for a feed.
func New(f config.Feed) (Source, error) {
	switch f.Input.Kind {
	case config.InputRTLFM:
		return &command{argv: RTLFMArgs(f)}, nil
	case config.InputSoapy:
		return &command{argv: RXFMArgs(f)}, nil
	case config.InputCommand:
		return &command{argv: f.Input.Command}, nil
	case config.InputTCP:
		return &tcp{addr: f.Input.Addr}, nil
	}
	return nil, fmt.Errorf("input: unknown kind %q", f.Input.Kind)
}

// sdrArgs are the options rtl_fm and rx_fm share: AM, 16 kHz output, their own squelch off
// (the daemon squelches), DC blocking, raw s16le to stdout.
func sdrArgs(bin string, f config.Feed) []string {
	argv := []string{bin}
	if f.Input.Device != "" {
		argv = append(argv, "-d", f.Input.Device)
	}
	argv = append(argv, "-M", "am", "-f", strconv.Itoa(f.FrequencyKHz*1000), "-s", "16000", "-l", "0", "-E", "dc")
	if f.Input.GainDB != nil {
		argv = append(argv, "-g", strconv.FormatFloat(*f.Input.GainDB, 'f', -1, 64))
	}
	if f.Input.PPM != 0 {
		argv = append(argv, "-p", strconv.Itoa(f.Input.PPM))
	}
	return append(argv, "-")
}

// RTLFMArgs is the rtl_fm command line for an RTL-SDR dongle.
func RTLFMArgs(f config.Feed) []string { return sdrArgs("rtl_fm", f) }

// RXFMArgs is the rx_fm (rx_tools) command line for a SoapySDR device.
func RXFMArgs(f config.Feed) []string { return sdrArgs("rx_fm", f) }

type command struct{ argv []string }

func (c *command) String() string { return fmt.Sprint(c.argv) }

func (c *command) Open(ctx context.Context) (io.ReadCloser, error) {
	cmd := exec.CommandContext(ctx, c.argv[0], c.argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &proc{cmd: cmd, out: out, stderr: stderr, done: make(chan struct{})}
	go p.drainStderr()
	return p, nil
}

type proc struct {
	cmd    *exec.Cmd
	out    io.ReadCloser
	stderr io.ReadCloser
	once   sync.Once
	done   chan struct{}
	last   string // last stderr line, for logs
	mu     sync.Mutex
}

func (p *proc) drainStderr() {
	defer close(p.done)
	sc := bufio.NewScanner(p.stderr)
	for sc.Scan() {
		p.mu.Lock()
		p.last = sc.Text()
		p.mu.Unlock()
	}
}

func (p *proc) Read(b []byte) (int, error) { return p.out.Read(b) }

func (p *proc) Close() error {
	var err error
	p.once.Do(func() {
		if p.cmd.Process != nil {
			_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGTERM)
		}
		_ = p.out.Close()
		err = p.cmd.Wait()
		<-p.done
		p.mu.Lock()
		if p.last != "" && err != nil {
			err = fmt.Errorf("%w (last output: %s)", err, p.last)
		}
		p.mu.Unlock()
	})
	return err
}

type tcp struct{ addr string }

func (t *tcp) String() string { return "tcp://" + t.addr }

func (t *tcp) Open(ctx context.Context) (io.ReadCloser, error) {
	var d net.Dialer
	return d.DialContext(ctx, "tcp", t.addr)
}

// Handler receives the stream.
type Handler struct {
	// Start is called whenever a source (re)starts, before its first frame; the caller
	// re-anchors its sample clock.
	Start func()
	// Frame receives each 20 ms frame. The slice is reused after Frame returns.
	Frame func(pcm []int16)
	// Restart is called after a source ended or stalled, with the reason.
	Restart func(err error)
}

// Run reads src until ctx ends, restarting it when it ends or produces no data for stall.
func Run(ctx context.Context, src Source, stall time.Duration, log *slog.Logger, h Handler, restartNow <-chan struct{}) {
	backoff := time.Second
	for ctx.Err() == nil {
		started := time.Now()
		err := runOnce(ctx, src, stall, h, restartNow)
		if ctx.Err() != nil {
			return
		}
		if h.Restart != nil {
			h.Restart(err)
		}
		if time.Since(started) > time.Minute {
			backoff = time.Second
		}
		wait := backoff/2 + rand.N(backoff/2+1)
		log.Warn("input ended; restarting", "source", src.String(), "err", err, "in", wait.Round(time.Millisecond))
		select {
		case <-ctx.Done():
			return
		case <-restartNow:
		case <-time.After(wait):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

var (
	errStalled = errors.New("input stalled")
	errRestart = errors.New("restart requested")
)

func runOnce(ctx context.Context, src Source, stall time.Duration, h Handler, restartNow <-chan struct{}) error {
	rc, err := src.Open(ctx)
	if err != nil {
		return err
	}
	var reason error
	var mu sync.Mutex
	stop := func(why error) {
		mu.Lock()
		if reason == nil {
			reason = why
		}
		mu.Unlock()
		_ = rc.Close()
	}
	timer := time.AfterFunc(stall, func() { stop(errStalled) })
	defer timer.Stop()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			stop(ctx.Err())
		case <-restartNow:
			stop(errRestart)
		case <-done:
		}
	}()

	if h.Start != nil {
		h.Start()
	}
	buf := make([]byte, 0, frameBytes*8)
	chunk := make([]byte, frameBytes*4)
	pcm := make([]int16, FrameSamples)
	for {
		n, rerr := rc.Read(chunk)
		if n > 0 {
			timer.Reset(stall)
			buf = append(buf, chunk[:n]...)
			for len(buf) >= frameBytes {
				for i := range pcm {
					pcm[i] = int16(binary.LittleEndian.Uint16(buf[2*i:]))
				}
				h.Frame(pcm)
				buf = append(buf[:0], buf[frameBytes:]...)
			}
		}
		if rerr != nil {
			cerr := rc.Close()
			mu.Lock()
			defer mu.Unlock()
			if reason != nil {
				return reason
			}
			if errors.Is(rerr, io.EOF) {
				rerr = errors.New("source ended")
			}
			return errors.Join(rerr, cerr)
		}
	}
}

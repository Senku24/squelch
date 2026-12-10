// Package throttle is an in-process HTTP reverse proxy that shapes traffic between a player and
// an origin like a mobile network (contracts/relay.md §5 "4G profile"): round-trip time with
// jitter, a bandwidth cap per direction shared by all requests (one radio link), and rare
// per-packet delay spikes.
//
// It shapes at the HTTP layer: each request pays half an RTT up and half an RTT down, bytes are
// serialised through the link in MSS-sized packets, and a spiked packet holds up the rest of its
// response (head-of-line blocking, as in TCP). TCP/TLS handshakes and slow start are not modelled.
package throttle

import (
	"context"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Profile describes a network.
type Profile struct {
	Name      string        `json:"name"`
	RTT       time.Duration `json:"rtt"`
	Jitter    time.Duration `json:"jitter"`     // the RTT varies uniformly within ±Jitter per request
	DownBps   int64         `json:"down_bps"`   // 0 = unlimited
	UpBps     int64         `json:"up_bps"`     // 0 = unlimited
	SpikeProb float64       `json:"spike_prob"` // per packet
	Spike     time.Duration `json:"spike"`      // extra delay of a spiked packet
}

// Profiles by name. "4g" is the contract's throttled profile.
var Profiles = map[string]Profile{
	"none": {Name: "none"},
	"4g": {Name: "4g", RTT: 150 * time.Millisecond, Jitter: 40 * time.Millisecond, DownBps: 1_500_000, UpBps: 750_000,
		SpikeProb: 0.005, Spike: 300 * time.Millisecond},
}

// MSS is the packet size used for serialisation and spikes.
const MSS = 1460

// Stats counts proxy activity.
type Stats struct {
	Requests  int64 `json:"requests"`
	BytesDown int64 `json:"bytes_down"`
	BytesUp   int64 `json:"bytes_up"`
	Spikes    int64 `json:"spikes"`
	Errors    int64 `json:"errors"`
}

// Proxy forwards every request to Target (scheme and host; path and query are kept).
type Proxy struct {
	Target  *url.URL
	Profile Profile
	client  *http.Client
	down    link
	up      link

	rmu sync.Mutex
	rng *rand.Rand

	requests, bytesDown, bytesUp, spikes, errors atomic.Int64
}

// New returns a proxy to target with profile p; seed makes jitter and spikes reproducible.
func New(target *url.URL, p Profile, seed uint64) *Proxy {
	return &Proxy{
		Target: target, Profile: p,
		client: &http.Client{Transport: &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 16, IdleConnTimeout: 90 * time.Second},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		down: link{bps: p.DownBps},
		up:   link{bps: p.UpBps},
		rng:  rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)),
	}
}

// Stats returns counters so far.
func (p *Proxy) Stats() Stats {
	return Stats{Requests: p.requests.Load(), BytesDown: p.bytesDown.Load(), BytesUp: p.bytesUp.Load(), Spikes: p.spikes.Load(), Errors: p.errors.Load()}
}

func (p *Proxy) rtt() time.Duration {
	if p.Profile.RTT == 0 {
		return 0
	}
	p.rmu.Lock()
	defer p.rmu.Unlock()
	j := time.Duration(0)
	if p.Profile.Jitter > 0 {
		j = time.Duration(p.rng.Int64N(int64(2*p.Profile.Jitter)+1)) - p.Profile.Jitter
	}
	return max(0, p.Profile.RTT+j)
}

// spiked reports whether the next packet is delayed.
func (p *Proxy) spiked() bool {
	if p.Profile.SpikeProb <= 0 {
		return false
	}
	p.rmu.Lock()
	defer p.rmu.Unlock()
	return p.rng.Float64() < p.Profile.SpikeProb
}

// transfer pushes n bytes through l, paying serialisation and any spikes.
func (p *Proxy) transfer(ctx context.Context, l *link, n int) error {
	for n > 0 {
		k := min(n, MSS)
		n -= k
		if err := l.send(ctx, k); err != nil {
			return err
		}
		if p.spiked() {
			p.spikes.Add(1)
			if err := sleep(ctx, p.Profile.Spike); err != nil {
				return err
			}
		}
	}
	return nil
}

var hopByHop = []string{"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade"}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.requests.Add(1)
	ctx := r.Context()
	rtt := p.rtt()
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		p.fail(w, http.StatusBadRequest)
		return
	}
	reqBytes := len(r.Method) + len(r.URL.RequestURI()) + 12 + headerBytes(r.Header) + len(body)
	p.bytesUp.Add(int64(reqBytes))
	if sleep(ctx, rtt/2) != nil || p.transfer(ctx, &p.up, reqBytes) != nil {
		return
	}

	u := *p.Target
	u.Path, u.RawPath, u.RawQuery = r.URL.Path, r.URL.RawPath, r.URL.RawQuery
	out, err := http.NewRequestWithContext(ctx, r.Method, u.String(), strings.NewReader(string(body)))
	if err != nil {
		p.fail(w, http.StatusBadGateway)
		return
	}
	out.Header = r.Header.Clone()
	for _, h := range hopByHop {
		out.Header.Del(h)
	}
	resp, err := p.client.Do(out)
	if err != nil {
		if ctx.Err() == nil {
			p.fail(w, http.StatusBadGateway)
		}
		return
	}
	defer resp.Body.Close()

	if sleep(ctx, rtt-rtt/2) != nil || p.transfer(ctx, &p.down, 17+headerBytes(resp.Header)) != nil {
		return
	}
	for k, v := range resp.Header {
		w.Header()[k] = v
	}
	for _, h := range hopByHop {
		w.Header().Del(h)
	}
	w.WriteHeader(resp.StatusCode)
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, MSS)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if p.transfer(ctx, &p.down, n) != nil {
				return
			}
			if _, err := w.Write(buf[:n]); err != nil {
				return
			}
			p.bytesDown.Add(int64(n))
			if flusher != nil {
				flusher.Flush()
			}
		}
		if rerr != nil {
			return
		}
	}
}

func (p *Proxy) fail(w http.ResponseWriter, code int) {
	p.errors.Add(1)
	http.Error(w, http.StatusText(code), code)
}

func headerBytes(h http.Header) int {
	n := 2
	for k, vs := range h {
		for _, v := range vs {
			n += len(k) + len(v) + 4
		}
	}
	return n
}

// link is one direction of the radio link: a FIFO that serialises bytes at bps.
type link struct {
	mu   sync.Mutex
	bps  int64
	free time.Time // when the link finishes what is already queued
}

func (l *link) send(ctx context.Context, n int) error {
	if l.bps <= 0 {
		return nil
	}
	l.mu.Lock()
	now := time.Now()
	start := l.free
	if start.Before(now) {
		start = now
	}
	l.free = start.Add(time.Duration(int64(n) * 8 * int64(time.Second) / l.bps))
	done := l.free
	l.mu.Unlock()
	return sleep(ctx, time.Until(done))
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Package player is a headless LL-HLS audio player for the latency harness. It behaves like a
// phone player at the live edge (contracts/relay.md §5):
//
//   - loads the media playlist (or picks the Opus variant of a multivariant playlist);
//   - starts PART-HOLD-BACK behind the newest listed part, fetching the init segment and those
//     parts in parallel;
//   - then follows the live edge with blocking playlist reloads (_HLS_msn/_HLS_part) while it
//     fetches the preload-hinted part at the same time;
//   - demuxes fMP4, decodes Opus, models playback on the wall clock (internal/playback) and
//     detects beeps (internal/goertzel) in the decoded audio.
//
// A detected beep's ear time is when the playback model outputs its first window.
package player

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/squelch/squelch/packages/edgekit/opus"
	"github.com/squelch/squelch/tools/latency/internal/beeps"
	"github.com/squelch/squelch/tools/latency/internal/fmp4"
	"github.com/squelch/squelch/tools/latency/internal/goertzel"
	"github.com/squelch/squelch/tools/latency/internal/hls"
	"github.com/squelch/squelch/tools/latency/internal/playback"
)

// Decoder decodes one Opus packet (nil = packet-loss concealment) to 16 kHz mono PCM.
type Decoder interface {
	Decode(packet []byte) ([]int16, error)
}

// Config of a run.
type Config struct {
	URL          string        // multivariant or media playlist
	Client       *http.Client  // default: a client without an overall timeout
	StartBuffer  time.Duration // media behind the live edge at start; 0 = playlist PART-HOLD-BACK
	ResumeBuffer time.Duration // media needed to resume after a stall; 0 = PART-TARGET
	Decoder      Decoder       // default: libopus (packages/edgekit/opus)
	Now          func() time.Time
	Logf         func(format string, args ...any)
	OnHeard      func(beeps.Heard) // called as each beep's ear time becomes known
}

// Result of a run.
type Result struct {
	MediaURL     string           `json:"media_url"`
	StartWall    time.Time        `json:"start_wall"`
	StartMedia   time.Time        `json:"start_media"`
	LiveOffsetMs int64            `json:"live_offset_ms"` // start wall − start media: ear − media for every later sample without stalls
	Heard        []beeps.Heard    `json:"-"`
	NeverHeard   int              `json:"never_heard"` // beeps before the start position
	Stalls       []playback.Stall `json:"stalls"`
	StallMs      int64            `json:"stall_ms"`
	Gaps         int              `json:"gaps"`
	Parts        int              `json:"parts"`
	HintHits     int              `json:"hint_hits"` // parts that arrived through the preload hint
	Reloads      int              `json:"reloads"`
	Requests     int64            `json:"requests"`
	Errors       int64            `json:"errors"`
	BytesDown    int64            `json:"bytes_down"`
}

type key struct {
	msn int64
	idx int
}

func (a key) less(b key) bool { return a.msn < b.msn || (a.msn == b.msn && a.idx < b.idx) }

type player struct {
	cfg      Config
	client   *http.Client
	init     *fmp4.Init
	dec      Decoder
	det      *goertzel.Detector
	model    *playback.Model
	pending  []goertzel.Onset
	res      Result
	last     key
	haveLast bool

	requests, errors, bytes atomic.Int64
}

// ErrNotOpus is returned for a stream the harness cannot decode.
var ErrNotOpus = errors.New("player: the harness decodes Opus only (use the opus variant)")

// Run plays until ctx is done, then drains the buffer (ear times of media already downloaded)
// and returns. Errors are startup failures; once playing, request errors are retried and counted.
func Run(ctx context.Context, cfg Config) (*Result, error) {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	p := &player{cfg: cfg, client: cfg.Client, dec: cfg.Decoder}
	if p.client == nil {
		p.client = &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 8, IdleConnTimeout: 90 * time.Second}}
	}
	if p.dec == nil {
		d, err := opus.NewDecoder()
		if err != nil {
			return nil, err
		}
		defer d.Close()
		p.dec = d
	}
	p.det = goertzel.New(opus.SampleRate, goertzel.BeepFreqs())
	err := p.run(ctx)
	p.finish()
	if err != nil && ctx.Err() == nil {
		return &p.res, err
	}
	if p.res.StartWall.IsZero() {
		if err == nil {
			err = ctx.Err()
		}
		return &p.res, fmt.Errorf("player: playback never started: %w", err)
	}
	return &p.res, nil
}

func (p *player) run(ctx context.Context) error {
	mediaURL, err := p.mediaURL(ctx, p.cfg.URL)
	if err != nil {
		return err
	}
	p.res.MediaURL = mediaURL.String()
	pl, err := p.playlist(ctx, mediaURL, nil)
	if err != nil {
		return err
	}
	if pl.MapURI == "" {
		return errors.New("player: media playlist without EXT-X-MAP")
	}
	p.model = &playback.Model{StartBuffer: p.cfg.StartBuffer, ResumeBuffer: p.cfg.ResumeBuffer}
	if p.model.StartBuffer == 0 {
		p.model.StartBuffer = pl.PartHoldBack
		if p.model.StartBuffer == 0 {
			p.model.StartBuffer = 3 * pl.PartTarget
		}
	}
	if p.model.ResumeBuffer == 0 {
		p.model.ResumeBuffer = pl.PartTarget
	}
	parts := pl.Parts()
	if len(parts) == 0 || pl.PartTarget == 0 {
		return errors.New("player: not a low-latency playlist (no EXT-X-PART)")
	}
	// Start PART-HOLD-BACK behind the live edge: the newest parts that add up to it.
	first, sum := len(parts), time.Duration(0)
	for first > 0 && sum < p.model.StartBuffer {
		first--
		sum += parts[first].Duration
	}
	start := parts[first:]

	// Fetch the init segment and the start parts in parallel; process in order.
	type got struct {
		body []byte
		at   time.Time
		err  error
	}
	results := make([]got, len(start)+1)
	var wg sync.WaitGroup
	fetch := func(i int, u *url.URL) {
		defer wg.Done()
		b, err := p.get(ctx, u)
		results[i] = got{b, p.cfg.Now(), err}
	}
	wg.Add(len(results))
	go fetch(0, mediaURL.ResolveReference(mustParse(pl.MapURI)))
	for i, pt := range start {
		go fetch(i+1, mediaURL.ResolveReference(mustParse(pt.URI)))
	}
	wg.Wait()
	if results[0].err != nil {
		return fmt.Errorf("player: init segment: %w", results[0].err)
	}
	if p.init, err = fmp4.ParseInit(results[0].body); err != nil {
		return err
	}
	if p.init.Codec != "Opus" {
		return ErrNotOpus
	}
	for i, pt := range start {
		r := results[i+1]
		if r.err != nil {
			return fmt.Errorf("player: start part %s: %w", pt.URI, r.err)
		}
		if err := p.process(key{pt.MSN, pt.Index}, r.body, r.at); err != nil {
			return err
		}
	}
	return p.follow(ctx, mediaURL, pl)
}

// follow tracks the live edge until ctx is done.
func (p *player) follow(ctx context.Context, mediaURL *url.URL, pl *hls.Playlist) error {
	backoff := 100 * time.Millisecond
	for ctx.Err() == nil {
		// Parts listed but not yet processed (we fell behind, or the hint failed).
		for _, pt := range pl.Parts() {
			k := key{pt.MSN, pt.Index}
			if p.haveLast && !p.last.less(k) {
				continue
			}
			b, err := p.get(ctx, mediaURL.ResolveReference(mustParse(pt.URI)))
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				p.cfg.Logf("player: part %s: %v", pt.URI, err)
				continue // played through as a gap
			}
			if err := p.process(k, b, p.cfg.Now()); err != nil {
				return err
			}
		}

		msn, idx := pl.NextPart()
		next := key{msn, idx}
		type hintRes struct {
			body []byte
			at   time.Time
			err  error
		}
		hintCh := make(chan hintRes, 1)
		if pl.PreloadHint != "" {
			hu := mediaURL.ResolveReference(mustParse(pl.PreloadHint))
			go func() {
				b, err := p.get(ctx, hu)
				hintCh <- hintRes{b, p.cfg.Now(), err}
			}()
		} else {
			hintCh <- hintRes{err: errors.New("no preload hint")}
		}
		npl, err := p.playlist(ctx, mediaURL, &next)
		h := <-hintCh
		if h.err == nil {
			p.res.HintHits++
			if err := p.process(next, h.body, h.at); err != nil {
				return err
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			p.cfg.Logf("player: blocking reload %d.%d: %v", next.msn, next.idx, err)
			if sleep(ctx, backoff) != nil {
				return nil
			}
			backoff = min(2*backoff, 2*time.Second)
			continue
		}
		backoff = 100 * time.Millisecond
		p.res.Reloads++
		pl = npl
	}
	return nil
}

// process demuxes, decodes and schedules one part fetched at `at`.
func (p *player) process(k key, body []byte, at time.Time) error {
	samples, err := fmp4.ParseFragments(p.init, body)
	if err != nil {
		p.errors.Add(1)
		p.cfg.Logf("player: part %d.%d: %v", k.msn, k.idx, err)
		return nil
	}
	if p.haveLast && !p.last.less(k) {
		return nil
	}
	p.last, p.haveLast = k, true
	p.res.Parts++
	if len(samples) == 0 {
		return nil
	}
	for _, s := range samples {
		pcm, err := p.dec.Decode(s.Data)
		if err != nil {
			if pcm, err = p.dec.Decode(nil); err != nil {
				return fmt.Errorf("player: opus: %w", err)
			}
		}
		p.pending = append(p.pending, p.det.Push(p.media(s.DTS), pcm)...)
	}
	end := samples[len(samples)-1]
	p.model.Push(at, p.media(samples[0].DTS), p.media(end.DTS+int64(end.Duration)))
	if p.res.StartWall.IsZero() {
		if w, m, ok := p.model.Start(); ok {
			p.res.StartWall, p.res.StartMedia = w, time.Unix(0, int64(m))
			p.res.LiveOffsetMs = w.Sub(p.res.StartMedia).Milliseconds()
			p.cfg.Logf("player: playing from media %s, %d ms behind the wall clock", p.res.StartMedia.UTC().Format("15:04:05.000"), p.res.LiveOffsetMs)
		}
	}
	p.resolve()
	return nil
}

// media converts ticks to media time (unix time on the feed timeline) without overflow.
func (p *player) media(dts int64) time.Duration {
	ts := int64(p.init.Timescale)
	return time.Duration(dts/ts)*time.Second + time.Duration(dts%ts)*time.Second/time.Duration(ts)
}

// resolve turns onsets the play head has passed into heard beeps.
func (p *player) resolve() {
	keep := p.pending[:0]
	for _, o := range p.pending {
		ear, st := p.model.EarTime(o.Media)
		switch st {
		case playback.Heard:
			h := beeps.Heard{FreqHz: o.FreqHz, Media: o.Media, Ear: ear}
			p.res.Heard = append(p.res.Heard, h)
			if p.cfg.OnHeard != nil {
				p.cfg.OnHeard(h)
			}
		case playback.Never:
			p.res.NeverHeard++
		default:
			keep = append(keep, o)
		}
	}
	p.pending = keep
}

// finish records stalls, then plays out what is buffered so its beeps get ear times.
func (p *player) finish() {
	p.res.Requests, p.res.Errors, p.res.BytesDown = p.requests.Load(), p.errors.Load(), p.bytes.Load()
	if p.model == nil {
		return
	}
	now := p.cfg.Now()
	p.model.Advance(now)
	p.res.Stalls = p.model.Stalls()
	for _, s := range p.res.Stalls {
		end := s.End
		if end.IsZero() {
			end = now
		}
		p.res.StallMs += end.Sub(s.Start).Milliseconds()
	}
	p.res.Gaps = p.model.Gaps()
	p.model.Advance(now.Add(p.model.Buffered()))
	p.resolve()
}

// mediaURL resolves a multivariant playlist to its Opus media playlist.
func (p *player) mediaURL(ctx context.Context, raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	b, err := p.get(ctx, u)
	if err != nil {
		return nil, err
	}
	if !hls.IsMaster(string(b)) {
		return u, nil
	}
	vs, err := hls.ParseMaster(string(b))
	if err != nil {
		return nil, err
	}
	for _, v := range vs {
		if v.HasCodec("opus") {
			return u.ResolveReference(mustParse(v.URI)), nil
		}
	}
	return nil, ErrNotOpus
}

// playlist fetches the media playlist, blocking until part `next` exists when set.
func (p *player) playlist(ctx context.Context, u *url.URL, next *key) (*hls.Playlist, error) {
	q := *u
	if next != nil {
		v := q.Query()
		v.Set("_HLS_msn", strconv.FormatInt(next.msn, 10))
		v.Set("_HLS_part", strconv.Itoa(next.idx))
		q.RawQuery = v.Encode()
	}
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second) // the origin answers 503 after 6 s
	defer cancel()
	b, err := p.get(rctx, &q)
	if err != nil {
		return nil, err
	}
	pl, err := hls.Parse(string(b))
	if err != nil {
		p.errors.Add(1)
	}
	return pl, err
}

// HTTPError is a non-2xx response.
type HTTPError struct {
	URL  string
	Code int
}

func (e *HTTPError) Error() string { return fmt.Sprintf("GET %s: HTTP %d", e.URL, e.Code) }

func (p *player) get(ctx context.Context, u *url.URL) ([]byte, error) {
	p.requests.Add(1)
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		if ctx.Err() == nil {
			p.errors.Add(1)
		}
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	p.bytes.Add(int64(len(b)))
	if err != nil {
		if ctx.Err() == nil {
			p.errors.Add(1)
		}
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		p.errors.Add(1)
		return nil, &HTTPError{URL: redact(u), Code: resp.StatusCode}
	}
	return b, nil
}

// redact drops the query and the signed token from logged URLs:
// /v1/live/{feed}/{rendition}/{token}/... → .../REDACTED/...
func redact(u *url.URL) string {
	c := *u
	c.RawQuery = ""
	if el := strings.Split(c.Path, "/"); len(el) > 5 && el[1] == "v1" && el[2] == "live" {
		el[5] = "REDACTED"
		c.Path, c.RawPath = strings.Join(el, "/"), ""
	}
	return c.String()
}

func mustParse(ref string) *url.URL {
	u, err := url.Parse(ref)
	if err != nil {
		return &url.URL{Path: ref}
	}
	return u
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

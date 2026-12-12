// Package fakeorigin is an in-process LL-HLS origin for tests. It serves one live Opus feed
// shaped like the relay's output (contracts/relay.md §3–§4: 2 s segments, 400 ms parts,
// timescale 48000, media time = unix ms, blocking playlist reload, blocking preload-hint parts)
// whose audio is silence plus the simulator's coded beeps (700 + 150·(i mod 8) Hz, 300 ms,
// -12 dBFS). Everything about timing is known, so a test can check the harness end to end:
//
//   - beep i airs at Base + (i+1)·BeepEvery (its beep-log air_ms);
//   - its first frame sits at media time air + MediaDelay (the relay's timeline offset);
//   - part p, covering media [p·400, p·400+400) ms, is published at (p+1)·400 ms + Publish.
package fakeorigin

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/squelch/squelch/packages/edgekit/opus"
	"github.com/squelch/squelch/tools/latency/internal/beeps"
	"github.com/squelch/squelch/tools/latency/internal/fmp4"
)

const (
	partMs       = 400
	partsPerSeg  = 5
	frameMs      = 20
	framesPart   = partMs / frameMs
	ticksPerMs   = 48
	blockTimeout = 6 * time.Second // 3 × target duration
	beepMs       = 300
	beepDBFS     = -12
	classes      = 8
)

// Config of the origin.
type Config struct {
	FeedID     string
	Base       time.Time     // beep schedule origin (rounded down to 20 ms); also the first media available
	BeepEvery  time.Duration // multiple of 20 ms
	MediaDelay time.Duration // media time − air time of every beep; multiple of 20 ms
	Publish    time.Duration // publish lag after a part's end (the relay's jitter, 200 ms)
	Now        func() time.Time
}

// Origin is an http.Handler.
type Origin struct {
	cfg      Config
	baseMs   int64
	firstP   int64 // first part available
	silence  []byte
	beepPk   [classes][][]byte
	init     []byte
	requests atomic.Int64
}

// New encodes the beep tones with libopus and returns the origin.
func New(cfg Config) (*Origin, error) {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.BeepEvery%(frameMs*time.Millisecond) != 0 || cfg.MediaDelay%(frameMs*time.Millisecond) != 0 || cfg.BeepEvery < time.Second {
		return nil, fmt.Errorf("fakeorigin: BeepEvery (≥ 1 s) and MediaDelay must be multiples of 20 ms")
	}
	o := &Origin{cfg: cfg, baseMs: cfg.Base.UnixMilli() / frameMs * frameMs}
	o.firstP = ceilDiv(o.baseMs, partMs)
	enc, err := opus.NewEncoder()
	if err != nil {
		return nil, err
	}
	defer enc.Close()
	if o.silence, err = enc.Encode(make([]int16, opus.FrameSamples)); err != nil {
		return nil, err
	}
	for c := range classes {
		if err := enc.Reset(); err != nil {
			return nil, err
		}
		pcm := Tone(700+150*float64(c), beepMs*opus.SampleRate/1000, beepDBFS)
		for f := 0; f+opus.FrameSamples <= len(pcm); f += opus.FrameSamples {
			pk, err := enc.Encode(pcm[f : f+opus.FrameSamples])
			if err != nil {
				return nil, err
			}
			o.beepPk[c] = append(o.beepPk[c], pk)
		}
	}
	o.init = fmp4.OpusInit(opus.SampleRate, uint16(enc.Lookahead()*3))
	return o, nil
}

// Tone is the simulator's beep: a sine at dBFS with 5 ms raised-cosine ramps (16 kHz).
func Tone(hz float64, n int, dBFS float64) []int16 {
	amp := math.Pow(10, dBFS/20) * math.MaxInt16
	ramp := opus.SampleRate * 5 / 1000
	pcm := make([]int16, n)
	for i := range pcm {
		g := 1.0
		if k := min(i, n-1-i); k < ramp {
			g = 0.5 - 0.5*math.Cos(math.Pi*float64(k)/float64(ramp))
		}
		pcm[i] = int16(g * amp * math.Sin(2*math.Pi*hz*float64(i)/opus.SampleRate))
	}
	return pcm
}

// Requests counts HTTP requests served.
func (o *Origin) Requests() int64 { return o.requests.Load() }

// AirMs is beep i's air time.
func (o *Origin) AirMs(i int) int64 { return o.baseMs + int64(i+1)*o.cfg.BeepEvery.Milliseconds() }

// Records returns the beep-log records of beeps aired in [from, to].
func (o *Origin) Records(from, to time.Time) []beeps.Record {
	var out []beeps.Record
	for i := 0; o.AirMs(i) <= to.UnixMilli(); i++ {
		if a := o.AirMs(i); a >= from.UnixMilli() {
			out = append(out, beeps.Record{I: i, FeedID: o.cfg.FeedID, FreqHz: 700 + 150*float64(i%classes), AirMs: a, SentWallMs: a})
		}
	}
	return out
}

// WriteLog writes Records(from, to) as a JSONL beep log.
func (o *Origin) WriteLog(w io.Writer, from, to time.Time) error {
	enc := json.NewEncoder(w)
	for _, r := range o.Records(from, to) {
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	return nil
}

// packet returns the Opus packet of the frame starting at media ms t.
func (o *Origin) packet(t int64) []byte {
	every := o.cfg.BeepEvery.Milliseconds()
	rel := t - o.baseMs - o.cfg.MediaDelay.Milliseconds()
	if rel < every {
		return o.silence
	}
	i := rel/every - 1
	if off := rel - (i+1)*every; off < beepMs {
		return o.beepPk[i%classes][off/frameMs]
	}
	return o.silence
}

// fragment is part p (or, for a segment, parts p..p+n-1) as one moof+mdat.
func (o *Origin) fragment(p int64, n int) []byte {
	start := p * partMs
	pk := make([][]byte, 0, n*framesPart)
	for f := range n * framesPart {
		pk = append(pk, o.packet(start+int64(f)*frameMs))
	}
	return fmp4.Fragment(uint32(p), uint64(start*ticksPerMs), 960, pk)
}

func (o *Origin) publishedAt(p int64) time.Time {
	return time.UnixMilli((p + 1) * partMs).Add(o.cfg.Publish)
}

// latest is the newest published part at now.
func (o *Origin) latest(now time.Time) int64 {
	return floorDiv(now.Add(-o.cfg.Publish).UnixMilli(), partMs) - 1
}

// wait blocks until part p is published; false after the block timeout or on cancel.
func (o *Origin) wait(r *http.Request, p int64) bool {
	d := o.publishedAt(p).Sub(o.cfg.Now())
	if d <= 0 {
		return true
	}
	if d > blockTimeout {
		return false
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-r.Context().Done():
		return false
	}
}

func (o *Origin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.requests.Add(1)
	w.Header().Set("Access-Control-Allow-Origin", "*")
	elems := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	dir, name := "", elems[len(elems)-1]
	if len(elems) > 1 {
		dir = elems[len(elems)-2]
	}
	switch {
	case name == "master.m3u8":
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		io.WriteString(w, "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-INDEPENDENT-SEGMENTS\n"+
			"#EXT-X-STREAM-INF:BANDWIDTH=40000,AVERAGE-BANDWIDTH=28000,CODECS=\"opus\"\nopus.m3u8\n"+
			"#EXT-X-STREAM-INF:BANDWIDTH=48000,AVERAGE-BANDWIDTH=38000,CODECS=\"mp4a.40.2\"\naac.m3u8\n")
	case name == "opus.m3u8":
		o.playlist(w, r)
	case dir == "opus" && name == "init.mp4":
		w.Header().Set("Content-Type", "video/mp4")
		w.Write(o.init)
	case dir == "opus" && strings.HasSuffix(name, ".m4s"):
		o.media(w, r, strings.TrimSuffix(name, ".m4s"))
	default:
		http.NotFound(w, r)
	}
}

func (o *Origin) media(w http.ResponseWriter, r *http.Request, id string) {
	msnS, partS, isPart := strings.Cut(id, ".")
	msn, err := strconv.ParseInt(msnS, 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	p, n := msn*partsPerSeg, partsPerSeg
	if isPart {
		i, err := strconv.Atoi(partS)
		if err != nil || i < 0 || i >= partsPerSeg {
			http.NotFound(w, r)
			return
		}
		p, n = p+int64(i), 1
	}
	last := p + int64(n) - 1
	if p < o.firstP || last > o.latest(o.cfg.Now())+1 { // only the hinted part may be requested early
		http.NotFound(w, r)
		return
	}
	if !o.wait(r, last) {
		http.Error(w, "part not published in time", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "max-age=120, immutable")
	w.Write(o.fragment(p, n))
}

func (o *Origin) playlist(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if v := q.Get("_HLS_msn"); v != "" {
		msn, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			http.Error(w, "bad _HLS_msn", http.StatusBadRequest)
			return
		}
		target := msn*partsPerSeg + partsPerSeg - 1
		if ps := q.Get("_HLS_part"); ps != "" {
			i, err := strconv.Atoi(ps)
			if err != nil || i < 0 {
				http.Error(w, "bad _HLS_part", http.StatusBadRequest)
				return
			}
			target = msn*partsPerSeg + int64(i)
		}
		if !o.wait(r, target) {
			http.Error(w, "blocking reload timed out", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Cache-Control", "max-age=1")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	last := o.latest(o.cfg.Now())
	if last < o.firstP+partsPerSeg {
		http.Error(w, "no media yet", http.StatusNotFound)
		return
	}
	lastSeg := floorDiv(last+1, partsPerSeg) - 1
	startSeg := max(ceilDiv(o.firstP, partsPerSeg), lastSeg-3)
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:9\n#EXT-X-TARGETDURATION:2\n#EXT-X-PART-INF:PART-TARGET=0.4\n")
	b.WriteString("#EXT-X-SERVER-CONTROL:CAN-BLOCK-RELOAD=YES,PART-HOLD-BACK=1.2\n")
	fmt.Fprintf(&b, "#EXT-X-MEDIA-SEQUENCE:%d\n#EXT-X-MAP:URI=\"opus/init.mp4\"\n", startSeg)
	fmt.Fprintf(&b, "#EXT-X-PROGRAM-DATE-TIME:%s\n", time.UnixMilli(startSeg*2000).UTC().Format("2006-01-02T15:04:05.000Z"))
	for seg := startSeg; seg <= lastSeg+1; seg++ {
		for i := range int64(partsPerSeg) {
			if p := seg*partsPerSeg + i; p <= last && seg >= lastSeg-2 {
				fmt.Fprintf(&b, "#EXT-X-PART:DURATION=0.4,URI=\"opus/%d.%d.m4s\",INDEPENDENT=YES\n", seg, i)
			}
		}
		if seg <= lastSeg {
			fmt.Fprintf(&b, "#EXTINF:2.000,\nopus/%d.m4s\n", seg)
		}
	}
	next := last + 1
	fmt.Fprintf(&b, "#EXT-X-PRELOAD-HINT:TYPE=PART,URI=\"opus/%d.%d.m4s\"\n", next/partsPerSeg, next%partsPerSeg)
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	io.WriteString(w, b.String())
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}

func ceilDiv(a, b int64) int64 { return -floorDiv(-a, b) }

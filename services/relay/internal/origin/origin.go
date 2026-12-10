// Package origin is the public LL-HLS origin (contracts/relay.md §4): signed URLs, rt and d60
// renditions, blocking playlist reloads and blocking preload-hint parts.
package origin

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/squelch/squelch/packages/edgekit/urlsign"
	"github.com/squelch/squelch/services/relay/internal/metrics"
	"github.com/squelch/squelch/services/relay/internal/packager"
	"github.com/squelch/squelch/services/relay/internal/track"
)

// Feeds looks up served feeds.
type Feeds interface {
	Get(id string) (*packager.Feed, bool)
}

// Origin serves /v1/live/... .
type Origin struct {
	Feeds        Feeds
	Signer       *urlsign.Signer
	Now          func() time.Time
	Metrics      *metrics.Metrics
	Log          *slog.Logger
	BlockTimeout time.Duration // DefaultBlockTimeout: 3 × target duration
	JitterMs     int64
}

// DefaultBlockTimeout is the longest a blocking request waits: 3 × the 2 s target duration.
const DefaultBlockTimeout = 6 * time.Second

const (
	ctPlaylist = "application/vnd.apple.mpegurl"
	ctMP4      = "audio/mp4"
	aacSlackMs = 400 // AAC parts publish after the Opus part plus encoder delay
)

// Handler returns the origin's routes.
func (o *Origin) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/live/{feed}/{rendition}/{token}/{file}", o.serve)
	mux.HandleFunc("GET /v1/live/{feed}/{rendition}/{token}/{codec}/{file}", o.serve)
	mux.HandleFunc("OPTIONS /v1/live/", func(w http.ResponseWriter, r *http.Request) {
		cors(w.Header())
		w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
		w.Header().Set("Access-Control-Max-Age", "86400")
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

func cors(h http.Header) {
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Expose-Headers", "X-Squelch-Feed, X-Squelch-Rendition, X-Squelch-Latest-Msn")
}

// request is a parsed origin request.
type request struct {
	kind      string // master | playlist | init | segment | part
	codec     string
	msn, part int64
	hlsMsn    int64 // -1 if absent
	hlsPart   int64 // -1 if absent
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (s *statusWriter) WriteHeader(c int) {
	if s.code == 0 {
		s.code = c
	}
	s.ResponseWriter.WriteHeader(c)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.code == 0 {
		s.code = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

func (o *Origin) serve(rw http.ResponseWriter, r *http.Request) {
	w := &statusWriter{ResponseWriter: rw}
	feedID, rendition, token := r.PathValue("feed"), r.PathValue("rendition"), r.PathValue("token")
	h := w.Header()
	cors(h)
	h.Set("X-Squelch-Feed", feedID)
	h.Set("X-Squelch-Rendition", rendition)

	req, err := parse(r.PathValue("codec"), r.PathValue("file"), r.URL.Query())
	kind := req.kind
	if kind == "" {
		kind = "other"
	}
	defer func() {
		o.Metrics.Requests.WithLabelValues(kind, strconv.Itoa(w.code)).Inc()
	}()
	if errors.Is(err, errBadRequest) {
		fail(w, http.StatusBadRequest)
		return
	}
	if err != nil || (rendition != urlsign.RT && rendition != urlsign.D60) {
		fail(w, http.StatusNotFound)
		return
	}
	starting := req.kind == "master" || (req.kind == "playlist" && req.hlsMsn < 0)
	if err := o.Signer.Verify(feedID, rendition, token, o.Now(), starting); err != nil {
		fail(w, http.StatusForbidden)
		return
	}
	feed, ok := o.Feeds.Get(feedID)
	if !ok {
		fail(w, http.StatusNotFound)
		return
	}
	if req.kind == "master" {
		h.Set("Cache-Control", "no-cache")
		h.Set("Content-Type", ctPlaylist)
		_, _ = w.Write([]byte(master))
		return
	}
	t := feed.Opus
	if req.codec == packager.CodecAAC {
		t = feed.AAC
	}
	if t == nil {
		fail(w, http.StatusServiceUnavailable) // AAC fallback disabled (no ffmpeg); Opus unaffected
		return
	}
	switch req.kind {
	case "init":
		h.Set("Cache-Control", "max-age=86400")
		h.Set("Content-Type", ctMP4)
		_, _ = w.Write(t.Init)
	case "playlist":
		o.playlist(w, r, req, rendition, t)
	case "segment", "part":
		o.media(w, r, req, rendition, t)
	}
}

var errBadRequest = errors.New("bad request")

func parse(codec, file string, q map[string][]string) (request, error) {
	req := request{hlsMsn: -1, hlsPart: -1}
	if codec == "" {
		switch file {
		case "master.m3u8":
			req.kind = "master"
			return req, nil
		case "opus.m3u8", "aac.m3u8":
			req.kind, req.codec = "playlist", strings.TrimSuffix(file, ".m3u8")
		default:
			return req, errors.New("unknown file")
		}
		var err error
		if req.hlsMsn, err = queryInt(q, "_HLS_msn"); err != nil {
			return req, errBadRequest
		}
		if req.hlsPart, err = queryInt(q, "_HLS_part"); err != nil || (req.hlsPart >= 0 && req.hlsMsn < 0) {
			return req, errBadRequest
		}
		return req, nil
	}
	if codec != packager.CodecOpus && codec != packager.CodecAAC {
		return req, errors.New("unknown codec")
	}
	req.codec = codec
	if file == "init.mp4" {
		req.kind = "init"
		return req, nil
	}
	name, ok := strings.CutSuffix(file, ".m4s")
	if !ok {
		return req, errors.New("unknown file")
	}
	msnStr, partStr, isPart := strings.Cut(name, ".")
	msn, err := strconv.ParseInt(msnStr, 10, 64)
	if err != nil || msn < 0 {
		return req, errors.New("bad msn")
	}
	req.kind, req.msn = "segment", msn
	if isPart {
		p, err := strconv.ParseInt(partStr, 10, 64)
		if err != nil || p < 0 || p >= pps {
			return req, errors.New("bad part")
		}
		req.kind, req.part = "part", p
	}
	return req, nil
}

// queryInt returns -1 when absent.
func queryInt(q map[string][]string, k string) (int64, error) {
	v, ok := q[k]
	if !ok || len(v) == 0 {
		return -1, nil
	}
	n, err := strconv.ParseInt(v[0], 10, 64)
	if err != nil || n < 0 {
		return -1, errors.New("bad " + k)
	}
	return n, nil
}

func fail(w http.ResponseWriter, code int) {
	w.Header().Set("Cache-Control", "no-store")
	if code == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "1")
	}
	http.Error(w, http.StatusText(code), code)
}

func (o *Origin) block(ctx context.Context, t *track.Track, ready func(first, last int64, ok bool) bool) bool {
	start := time.Now()
	ok := t.Wait(ctx, o.BlockTimeout, ready)
	o.Metrics.BlockingWait.Observe(time.Since(start).Seconds())
	return ok
}

func (o *Origin) playlist(w http.ResponseWriter, r *http.Request, req request, rendition string, t *track.Track) {
	blocking := req.hlsMsn >= 0
	if rendition == urlsign.D60 {
		if blocking && !o.waitD60(w, r, req.hlsMsn) {
			return
		}
		o.writePlaylist(w, blocking, func() (string, int64, bool) { return renderD60(req.codec, t, o.Now().UnixMilli()) })
		return
	}
	if blocking {
		target := req.hlsMsn*pps + pps - 1 // whole segment
		if req.hlsPart >= 0 {
			target = req.hlsMsn*pps + req.hlsPart // may roll into the next segment
		}
		if _, last, ok := t.Range(); ok && req.hlsMsn > floorDiv(last+1, pps)+2 {
			fail(w, http.StatusBadRequest) // more than two segments ahead (RFC 8216bis §6.2.5.2)
			return
		}
		if !o.block(r.Context(), t, func(first, last int64, ok bool) bool {
			return ok && last >= target && floorDiv(last+1, pps)-1 >= ceilDiv(first, pps)
		}) {
			fail(w, http.StatusServiceUnavailable)
			return
		}
	}
	o.writePlaylist(w, blocking, func() (string, int64, bool) { return renderRT(req.codec, t) })
}

// waitD60 holds a blocking d60 reload until segment msn crosses the 60 s line.
func (o *Origin) waitD60(w http.ResponseWriter, r *http.Request, msn int64) bool {
	now := o.Now().UnixMilli()
	if msn > d60Last(now)+2 {
		fail(w, http.StatusBadRequest)
		return false
	}
	wait := time.Duration((msn+1)*segmentMs+d60DelayMs-now) * time.Millisecond
	if wait <= 0 {
		return true
	}
	if wait > o.BlockTimeout {
		fail(w, http.StatusServiceUnavailable)
		return false
	}
	start := time.Now()
	defer func() { o.Metrics.BlockingWait.Observe(time.Since(start).Seconds()) }()
	select {
	case <-time.After(wait):
		return true
	case <-r.Context().Done():
		return false
	}
}

func (o *Origin) writePlaylist(w http.ResponseWriter, blocking bool, render func() (string, int64, bool)) {
	body, latest, ok := render()
	if !ok {
		fail(w, http.StatusServiceUnavailable) // no complete segment yet
		return
	}
	h := w.Header()
	if blocking {
		h.Set("Cache-Control", "max-age=1")
	} else {
		h.Set("Cache-Control", "no-cache")
	}
	h.Set("Content-Type", ctPlaylist)
	h.Set("X-Squelch-Latest-Msn", strconv.FormatInt(latest, 10))
	_, _ = w.Write([]byte(body))
}

func (o *Origin) media(w http.ResponseWriter, r *http.Request, req request, rendition string, t *track.Track) {
	if rendition == urlsign.D60 {
		// Parts are rt only; segments only once they ended 60 s ago.
		if req.kind == "part" || req.msn > d60Last(o.Now().UnixMilli()) {
			fail(w, http.StatusNotFound)
			return
		}
		if b, ok := t.Segment(req.msn); ok {
			writeMedia(w, b)
		} else {
			fail(w, http.StatusNotFound)
		}
		return
	}
	first, last := req.msn*pps, req.msn*pps+pps-1 // parts needed
	if req.kind == "part" {
		first = req.msn*pps + req.part
		last = first
	}
	get := func() ([]byte, bool) {
		if req.kind == "part" {
			p, ok := t.Part(first)
			return p.Data, ok
		}
		return t.Segment(req.msn)
	}
	if b, ok := get(); ok {
		writeMedia(w, b)
		return
	}
	// Not published: block if it is due within the timeout (preload hint), else 404.
	if f, _, ok := t.Range(); ok && first < f {
		fail(w, http.StatusNotFound) // evicted, or before a restart
		return
	}
	dueMs := (last+1)*400 + o.JitterMs
	if req.codec == packager.CodecAAC {
		dueMs += aacSlackMs
	}
	// Too far in the future to be a preload hint, or long overdue (never coming): 404.
	if untilDue := time.Duration(dueMs-o.Now().UnixMilli()) * time.Millisecond; untilDue > o.BlockTimeout || untilDue < -o.BlockTimeout {
		fail(w, http.StatusNotFound)
		return
	}
	o.block(r.Context(), t, func(_, l int64, ok bool) bool { return ok && l >= last })
	if b, ok := get(); ok {
		writeMedia(w, b)
		return
	}
	fail(w, http.StatusServiceUnavailable)
}

func writeMedia(w http.ResponseWriter, b []byte) {
	h := w.Header()
	h.Set("Cache-Control", "max-age=120, immutable")
	h.Set("Content-Type", ctMP4)
	h.Set("Content-Length", strconv.Itoa(len(b)))
	_, _ = w.Write(b)
}

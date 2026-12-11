// Package cdn drives HTTP load at LL-HLS playlist, part and segment URLs (contracts/relay.md
// §4), either from a synthetic listener mix or by replaying CDN access logs at a multiple of
// their original rate (the ACCEPTANCE C8 "100x listeners via CDN replay" scenario).
package cdn

import (
	"bufio"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Kind is the request class, reported separately because their latency budgets differ.
type Kind string

const (
	KindMaster        Kind = "master"         // master.m3u8
	KindPlaylist      Kind = "playlist"       // media playlist, no _HLS_msn (session start)
	KindPlaylistBlock Kind = "playlist_block" // blocking reload (_HLS_msn): may hold up to 3 x target
	KindInit          Kind = "init"           // init.mp4
	KindSegment       Kind = "segment"        // {msn}.m4s
	KindPart          Kind = "part"           // {msn}.{part}.m4s already published
	KindPartHint      Kind = "part_hint"      // the preload-hinted part: blocks until published
)

// Blocking reports whether the origin may legitimately hold the response.
func (k Kind) Blocking() bool { return k == KindPlaylistBlock || k == KindPartHint }

// Ref is a parsed relay URL path.
type Ref struct {
	Feed, Rendition, Token string
	Kind                   Kind
	Codec                  string
	MSN, Part              int // -1 when absent
	BlockMSN, BlockPart    int // _HLS_msn / _HLS_part, -1 when absent
}

// ParsePath parses /v1/live/{feed}/{rendition}/{token}/... with an optional query. ok is
// false for anything that is not a relay media URL.
func ParsePath(raw string) (Ref, bool) {
	r := Ref{MSN: -1, Part: -1, BlockMSN: -1, BlockPart: -1}
	u, err := url.Parse(raw)
	if err != nil {
		return r, false
	}
	p := u.Path
	i := strings.Index(p, "/v1/live/")
	if i < 0 {
		return r, false
	}
	seg := strings.Split(strings.TrimPrefix(p[i:], "/v1/live/"), "/")
	if len(seg) < 4 {
		return r, false
	}
	r.Feed, r.Rendition, r.Token = seg[0], seg[1], seg[2]
	if r.Rendition != "rt" && r.Rendition != "d60" {
		return r, false
	}
	rest := seg[3:]
	q := u.Query()
	if v, err := strconv.Atoi(q.Get("_HLS_msn")); err == nil {
		r.BlockMSN = v
		r.BlockPart = -1
		if v2, err := strconv.Atoi(q.Get("_HLS_part")); err == nil {
			r.BlockPart = v2
		}
	}
	switch len(rest) {
	case 1:
		name := rest[0]
		switch {
		case name == "master.m3u8":
			r.Kind = KindMaster
		case strings.HasSuffix(name, ".m3u8"):
			r.Codec = strings.TrimSuffix(name, ".m3u8")
			r.Kind = KindPlaylist
			if r.BlockMSN >= 0 {
				r.Kind = KindPlaylistBlock
			}
		default:
			return r, false
		}
	case 2:
		r.Codec = rest[0]
		name := rest[1]
		if name == "init.mp4" {
			r.Kind = KindInit
			break
		}
		base, ok := strings.CutSuffix(name, ".m4s")
		if !ok {
			return r, false
		}
		a, b, hasPart := strings.Cut(base, ".")
		msn, err := strconv.Atoi(a)
		if err != nil {
			return r, false
		}
		r.MSN = msn
		r.Kind = KindSegment
		if hasPart {
			part, err := strconv.Atoi(b)
			if err != nil {
				return r, false
			}
			r.Part = part
			r.Kind = KindPart
		}
	default:
		return r, false
	}
	if r.Codec != "" && r.Codec != "opus" && r.Codec != "aac" {
		return r, false
	}
	return r, true
}

// Path renders the ref back to a path (and query) under base, where base is a stream root
// ending in "/v1/live/{feed}/{rendition}/{token}/".
func (r Ref) Path(base string) string {
	if !strings.HasSuffix(base, "/") {
		base += "/"
	}
	switch r.Kind {
	case KindMaster:
		return base + "master.m3u8"
	case KindPlaylist:
		return base + r.Codec + ".m3u8"
	case KindPlaylistBlock:
		s := fmt.Sprintf("%s%s.m3u8?_HLS_msn=%d", base, r.Codec, r.BlockMSN)
		if r.BlockPart >= 0 {
			s += fmt.Sprintf("&_HLS_part=%d", r.BlockPart)
		}
		return s
	case KindInit:
		return base + r.Codec + "/init.mp4"
	case KindSegment:
		return fmt.Sprintf("%s%s/%d.m4s", base, r.Codec, r.MSN)
	case KindPart, KindPartHint:
		return fmt.Sprintf("%s%s/%d.%d.m4s", base, r.Codec, r.MSN, r.Part)
	}
	return base
}

// StreamBase turns a StreamGrant URL (…/{token}/opus.m3u8) into the stream root
// (…/{token}/) and the default codec.
func StreamBase(grantURL string) (base, codec string, err error) {
	u, err := url.Parse(grantURL)
	if err != nil {
		return "", "", err
	}
	ref, ok := ParsePath(u.Path)
	if !ok {
		return "", "", fmt.Errorf("%q is not a relay stream URL (/v1/live/{feed}/{rendition}/{token}/...)", grantURL)
	}
	i := strings.Index(u.Path, "/v1/live/")
	root := u.Path[:i] + "/v1/live/" + ref.Feed + "/" + ref.Rendition + "/" + ref.Token + "/"
	u.Path, u.RawQuery = root, ""
	codec = ref.Codec
	if codec == "" {
		codec = "opus"
	}
	return u.String(), codec, nil
}

// LiveEdge is what a player knows from the latest media playlist.
type LiveEdge struct {
	LastSegment int // newest complete segment msn (-1 if none)
	HintMSN     int // preload-hinted part (-1 if none)
	HintPart    int
}

var (
	reSeg  = regexp.MustCompile(`^[a-z]+/(\d+)\.m4s$`)
	reHint = regexp.MustCompile(`#EXT-X-PRELOAD-HINT:.*URI="[a-z]+/(\d+)\.(\d+)\.m4s"`)
)

// ParsePlaylist reads a media playlist and returns its live edge.
func ParsePlaylist(r io.Reader) (LiveEdge, error) {
	e := LiveEdge{LastSegment: -1, HintMSN: -1, HintPart: -1}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if m := reSeg.FindStringSubmatch(line); m != nil {
			if n, _ := strconv.Atoi(m[1]); n > e.LastSegment {
				e.LastSegment = n
			}
		} else if m := reHint.FindStringSubmatch(line); m != nil {
			e.HintMSN, _ = strconv.Atoi(m[1])
			e.HintPart, _ = strconv.Atoi(m[2])
		}
	}
	return e, sc.Err()
}

// PartsPerSegment is SEGMENT/PART = 2 s / 400 ms (contracts/relay.md §3).
const PartsPerSegment = 5

// LastPublishedPart is the part just before the hint.
func (e LiveEdge) LastPublishedPart() (msn, part int, ok bool) {
	if e.HintMSN < 0 {
		return 0, 0, false
	}
	msn, part = e.HintMSN, e.HintPart-1
	if part < 0 {
		msn, part = msn-1, PartsPerSegment-1
	}
	return msn, part, msn >= 0
}

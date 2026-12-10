// Package hls parses LL-HLS media playlists (RFC 8216bis) as the relay produces them
// (contracts/relay.md §4): segments, partial segments, server control, preload hints.
package hls

import (
	"bufio"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Part is a partial segment.
type Part struct {
	MSN         int64 // parent segment's media sequence number
	Index       int   // position within the parent segment
	Duration    time.Duration
	URI         string
	Independent bool
	Gap         bool
}

// Segment is a media segment. The last entry of Playlist.Segments may be the segment in
// progress: Complete is false and only Parts are known.
type Segment struct {
	MSN      int64
	Duration time.Duration
	URI      string
	Complete bool
	PDT      time.Time // EXT-X-PROGRAM-DATE-TIME, zero if absent
	Parts    []Part
}

// Playlist is a media playlist.
type Playlist struct {
	Version        int
	TargetDuration time.Duration
	PartTarget     time.Duration
	MediaSequence  int64
	CanBlockReload bool
	PartHoldBack   time.Duration
	HoldBack       time.Duration
	MapURI         string
	Segments       []Segment
	PreloadHint    string // URI of the hinted next part, if any
	EndList        bool
}

// Parts returns every listed part in order.
func (p *Playlist) Parts() []Part {
	var out []Part
	for _, s := range p.Segments {
		out = append(out, s.Parts...)
	}
	return out
}

// NextPart is the (msn, index) of the part after the last listed one: the in-progress segment's
// next index, or part 0 of the next segment when the last listed segment is complete.
func (p *Playlist) NextPart() (msn int64, index int) {
	if len(p.Segments) == 0 {
		return p.MediaSequence, 0
	}
	last := p.Segments[len(p.Segments)-1]
	if last.Complete {
		return last.MSN + 1, 0
	}
	return last.MSN, len(last.Parts)
}

// Parse parses a media playlist.
func Parse(text string) (*Playlist, error) {
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	if !sc.Scan() || strings.TrimSpace(sc.Text()) != "#EXTM3U" {
		return nil, errors.New("hls: missing #EXTM3U")
	}
	p := &Playlist{}
	var cur Segment
	var pdt time.Time
	var extinf time.Duration
	haveInf := false
	for line := 1; sc.Scan(); line++ {
		l := strings.TrimSpace(sc.Text())
		if l == "" {
			continue
		}
		if !strings.HasPrefix(l, "#") {
			if !haveInf {
				return nil, fmt.Errorf("hls: line %d: URI %q without #EXTINF", line, l)
			}
			cur.Duration, cur.URI, cur.Complete, cur.PDT = extinf, l, true, pdt
			p.Segments = append(p.Segments, cur)
			cur = Segment{MSN: cur.MSN + 1}
			haveInf, pdt = false, time.Time{}
			continue
		}
		tag, val, _ := strings.Cut(l, ":")
		var err error
		switch tag {
		case "#EXT-X-VERSION":
			p.Version, err = strconv.Atoi(val)
		case "#EXT-X-TARGETDURATION":
			p.TargetDuration, err = seconds(val)
		case "#EXT-X-MEDIA-SEQUENCE":
			if len(p.Segments) > 0 || len(cur.Parts) > 0 {
				return nil, fmt.Errorf("hls: line %d: EXT-X-MEDIA-SEQUENCE after the first segment", line)
			}
			p.MediaSequence, err = strconv.ParseInt(val, 10, 64)
			cur.MSN = p.MediaSequence
		case "#EXT-X-PART-INF":
			p.PartTarget, err = seconds(attrs(val)["PART-TARGET"])
		case "#EXT-X-SERVER-CONTROL":
			a := attrs(val)
			p.CanBlockReload = a["CAN-BLOCK-RELOAD"] == "YES"
			if v, ok := a["PART-HOLD-BACK"]; ok {
				p.PartHoldBack, err = seconds(v)
			}
			if v, ok := a["HOLD-BACK"]; ok && err == nil {
				p.HoldBack, err = seconds(v)
			}
		case "#EXT-X-MAP":
			p.MapURI = attrs(val)["URI"]
		case "#EXT-X-PROGRAM-DATE-TIME":
			pdt, err = time.Parse(time.RFC3339Nano, val)
		case "#EXT-X-PART":
			a := attrs(val)
			var d time.Duration
			if d, err = seconds(a["DURATION"]); err == nil {
				if a["URI"] == "" {
					return nil, fmt.Errorf("hls: line %d: EXT-X-PART without URI", line)
				}
				cur.Parts = append(cur.Parts, Part{MSN: cur.MSN, Index: len(cur.Parts), Duration: d, URI: a["URI"],
					Independent: a["INDEPENDENT"] == "YES", Gap: a["GAP"] == "YES"})
			}
		case "#EXTINF":
			d, _, _ := strings.Cut(val, ",")
			extinf, err = seconds(d)
			haveInf = true
		case "#EXT-X-PRELOAD-HINT":
			if a := attrs(val); a["TYPE"] == "PART" {
				p.PreloadHint = a["URI"]
			}
		case "#EXT-X-ENDLIST":
			p.EndList = true
		case "#EXT-X-SKIP":
			return nil, errors.New("hls: playlist delta updates (EXT-X-SKIP) are not supported")
		}
		if err != nil {
			return nil, fmt.Errorf("hls: line %d: %s: %w", line, tag, err)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(cur.Parts) > 0 {
		p.Segments = append(p.Segments, cur)
	}
	if p.TargetDuration == 0 {
		return nil, errors.New("hls: missing EXT-X-TARGETDURATION")
	}
	return p, nil
}

func seconds(s string) (time.Duration, error) {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || f < 0 {
		return 0, fmt.Errorf("bad duration %q", s)
	}
	return time.Duration(f * float64(time.Second)), nil
}

// attrs parses an attribute list: KEY=VALUE pairs, values optionally quoted (commas allowed
// inside quotes).
func attrs(s string) map[string]string {
	out := map[string]string{}
	for len(s) > 0 {
		k, rest, ok := strings.Cut(s, "=")
		if !ok {
			break
		}
		var v string
		if strings.HasPrefix(rest, `"`) {
			end := strings.IndexByte(rest[1:], '"')
			if end < 0 {
				v, rest = rest[1:], ""
			} else {
				v, rest = rest[1:end+1], rest[end+2:]
			}
			rest = strings.TrimPrefix(rest, ",")
		} else {
			v, rest, _ = strings.Cut(rest, ",")
		}
		out[strings.TrimSpace(k)] = v
		s = rest
	}
	return out
}

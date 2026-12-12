package hls

import (
	"bufio"
	"errors"
	"strconv"
	"strings"
)

// Variant is one EXT-X-STREAM-INF entry of a multivariant playlist.
type Variant struct {
	URI       string
	Bandwidth int64
	Codecs    []string // CODECS split on commas, e.g. ["opus"] or ["mp4a.40.2"]
}

// HasCodec reports whether the variant lists a codec whose name starts with prefix
// ("opus", "mp4a").
func (v Variant) HasCodec(prefix string) bool {
	for _, c := range v.Codecs {
		if strings.HasPrefix(strings.ToLower(c), strings.ToLower(prefix)) {
			return true
		}
	}
	return false
}

// IsMaster reports whether text is a multivariant playlist.
func IsMaster(text string) bool { return strings.Contains(text, "#EXT-X-STREAM-INF") }

// ParseMaster parses a multivariant playlist.
func ParseMaster(text string) ([]Variant, error) {
	sc := bufio.NewScanner(strings.NewReader(text))
	if !sc.Scan() || strings.TrimSpace(sc.Text()) != "#EXTM3U" {
		return nil, errors.New("hls: missing #EXTM3U")
	}
	var out []Variant
	var pending *Variant
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		switch {
		case l == "":
		case strings.HasPrefix(l, "#EXT-X-STREAM-INF:"):
			a := attrs(strings.TrimPrefix(l, "#EXT-X-STREAM-INF:"))
			v := Variant{}
			v.Bandwidth, _ = strconv.ParseInt(a["BANDWIDTH"], 10, 64)
			for c := range strings.SplitSeq(a["CODECS"], ",") {
				if c = strings.TrimSpace(c); c != "" {
					v.Codecs = append(v.Codecs, c)
				}
			}
			pending = &v
		case strings.HasPrefix(l, "#"):
		default:
			if pending != nil {
				pending.URI = l
				out = append(out, *pending)
				pending = nil
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, errors.New("hls: multivariant playlist without variants")
	}
	return out, nil
}

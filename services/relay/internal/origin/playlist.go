package origin

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/squelch/squelch/services/relay/internal/track"
)

const (
	pps          = track.PartsPerSegment
	segmentMs    = 2000
	d60DelayMs   = 60000
	windowSegs   = 15 // 30 s
	partSegments = 3  // complete segments that still list their parts
)

// partTarget is EXT-X-PART-INF:PART-TARGET per codec. AAC parts are whole 64 ms frames (6 or 7
// per 400 ms window), so the longest is 0.448 s and RFC 8216bis needs PART-TARGET >= that.
var partTarget = map[string]string{"opus": "0.4", "aac": "0.448"}

// partHoldBack is PART-HOLD-BACK per codec: the contract's 1.2 s for Opus; RFC 8216bis needs at
// least 3 × PART-TARGET, so AAC uses 1.344 s.
var partHoldBack = map[string]string{"opus": "1.2", "aac": "1.344"}

func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}

func ceilDiv(a, b int64) int64 { return -floorDiv(-a, b) }

// segRange is the run of complete segments a track holds.
func segRange(t *track.Track) (firstSeg, lastSeg, lastPart int64, ok bool) {
	first, last, ok := t.Range()
	if !ok {
		return 0, 0, 0, false
	}
	firstSeg, lastSeg = ceilDiv(first, pps), floorDiv(last+1, pps)-1
	return firstSeg, lastSeg, last, lastSeg >= firstSeg
}

func secs(ticks, timescale int64, exact bool) string {
	v := float64(ticks) / float64(timescale)
	if exact {
		return strconv.FormatFloat(v, 'f', 3, 64)
	}
	return strconv.FormatFloat(float64(int64(v*1000+0.5))/1000, 'f', -1, 64)
}

func pdt(ticks, timescale int64) string {
	return time.UnixMilli(ticks * 1000 / timescale).UTC().Format("2006-01-02T15:04:05.000Z")
}

// renderRT renders the LL-HLS media playlist. latest is the newest complete segment.
func renderRT(codec string, t *track.Track) (body string, latest int64, ok bool) {
	firstSeg, lastSeg, lastPart, ok := segRange(t)
	if !ok {
		return "", 0, false
	}
	start := max(firstSeg, lastSeg-windowSegs+1)
	parts, ok := t.Parts(start*pps, lastPart)
	if !ok {
		return "", 0, false
	}
	var b strings.Builder
	fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-VERSION:9\n#EXT-X-TARGETDURATION:2\n#EXT-X-PART-INF:PART-TARGET=%s\n", partTarget[codec])
	fmt.Fprintf(&b, "#EXT-X-SERVER-CONTROL:CAN-BLOCK-RELOAD=YES,PART-HOLD-BACK=%s\n", partHoldBack[codec])
	fmt.Fprintf(&b, "#EXT-X-MEDIA-SEQUENCE:%d\n#EXT-X-MAP:URI=\"%s/init.mp4\"\n", start, codec)
	fmt.Fprintf(&b, "#EXT-X-PROGRAM-DATE-TIME:%s\n", pdt(parts[0].Start, t.Timescale))
	for seg := start; seg <= lastSeg+1; seg++ {
		var dur int64
		for i := range pps {
			idx := seg*pps + int64(i)
			if idx > lastPart {
				break
			}
			p := parts[idx-start*pps]
			dur += p.Dur
			if seg >= lastSeg-partSegments+1 {
				fmt.Fprintf(&b, "#EXT-X-PART:DURATION=%s,URI=\"%s/%d.%d.m4s\",INDEPENDENT=YES\n", secs(p.Dur, t.Timescale, false), codec, seg, i)
			}
		}
		if seg <= lastSeg {
			fmt.Fprintf(&b, "#EXTINF:%s,\n%s/%d.m4s\n", secs(dur, t.Timescale, true), codec, seg)
		}
	}
	next := lastPart + 1
	fmt.Fprintf(&b, "#EXT-X-PRELOAD-HINT:TYPE=PART,URI=\"%s/%d.%d.m4s\"\n", codec, next/pps, next%pps)
	return b.String(), lastSeg, true
}

// d60Last is the newest segment a d60 viewer may get at nowMs: (msn+1)·2000 <= now − 60000.
func d60Last(nowMs int64) int64 { return floorDiv(nowMs-d60DelayMs, segmentMs) - 1 }

// renderD60 renders the 60 s delayed playlist: 15 whole segments, no parts. It advertises
// CAN-BLOCK-RELOAD so players reload with _HLS_msn (a continuing request; see README).
func renderD60(codec string, t *track.Track, nowMs int64) (body string, latest int64, ok bool) {
	firstSeg, lastSeg, _, ok := segRange(t)
	if !ok {
		return "", 0, false
	}
	end := min(lastSeg, d60Last(nowMs))
	if end < firstSeg {
		return "", 0, false
	}
	start := max(firstSeg, end-windowSegs+1)
	parts, ok := t.Parts(start*pps, end*pps+pps-1)
	if !ok {
		return "", 0, false
	}
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:2\n#EXT-X-SERVER-CONTROL:CAN-BLOCK-RELOAD=YES\n")
	fmt.Fprintf(&b, "#EXT-X-MEDIA-SEQUENCE:%d\n#EXT-X-MAP:URI=\"%s/init.mp4\"\n", start, codec)
	fmt.Fprintf(&b, "#EXT-X-PROGRAM-DATE-TIME:%s\n", pdt(parts[0].Start, t.Timescale))
	for seg := start; seg <= end; seg++ {
		var dur int64
		for _, p := range parts[(seg-start)*pps : (seg-start+1)*pps] {
			dur += p.Dur
		}
		fmt.Fprintf(&b, "#EXTINF:%s,\n%s/%d.m4s\n", secs(dur, t.Timescale, true), codec, seg)
	}
	return b.String(), end, true
}

// master is the multivariant playlist: Opus first, AAC-LC fallback second.
const master = `#EXTM3U
#EXT-X-VERSION:7
#EXT-X-INDEPENDENT-SEGMENTS
#EXT-X-STREAM-INF:BANDWIDTH=40000,AVERAGE-BANDWIDTH=28000,CODECS="opus"
opus.m3u8
#EXT-X-STREAM-INF:BANDWIDTH=48000,AVERAGE-BANDWIDTH=38000,CODECS="mp4a.40.2"
aac.m3u8
`

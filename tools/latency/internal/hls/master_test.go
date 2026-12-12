package hls

import "testing"

// The relay's multivariant playlist (contracts/relay.md §4).
const master = `#EXTM3U
#EXT-X-VERSION:7
#EXT-X-INDEPENDENT-SEGMENTS
#EXT-X-STREAM-INF:BANDWIDTH=40000,AVERAGE-BANDWIDTH=28000,CODECS="opus"
opus.m3u8
#EXT-X-STREAM-INF:BANDWIDTH=48000,AVERAGE-BANDWIDTH=38000,CODECS="mp4a.40.2"
aac.m3u8
`

func TestParseMaster(t *testing.T) {
	if !IsMaster(master) || IsMaster(live) {
		t.Fatal("IsMaster")
	}
	v, err := ParseMaster(master)
	if err != nil {
		t.Fatal(err)
	}
	if len(v) != 2 || v[0].URI != "opus.m3u8" || v[0].Bandwidth != 40000 || !v[0].HasCodec("opus") || v[0].HasCodec("mp4a") ||
		v[1].URI != "aac.m3u8" || !v[1].HasCodec("mp4a") {
		t.Fatalf("variants %+v", v)
	}
	if _, err := ParseMaster("#EXTM3U\n"); err == nil {
		t.Error("empty master: no error")
	}
	if _, err := ParseMaster("opus.m3u8\n"); err == nil {
		t.Error("missing header: no error")
	}
}

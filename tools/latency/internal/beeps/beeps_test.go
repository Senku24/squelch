package beeps

import (
	"math"
	"strings"
	"testing"
	"time"
)

const feed = "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b"

var t0 = time.UnixMilli(1765360000000)

func rec(i int, airOffsetMs int64) Record {
	return Record{I: i, FeedID: feed, FreqHz: 700 + 150*float64(i%8), AirMs: t0.UnixMilli() + airOffsetMs}
}

func TestRead(t *testing.T) {
	log := `{"i":1,"feed_id":"` + feed + `","freq_hz":850,"air_ms":1765360005000,"sent_wall_ms":1765360005001}
{"i":0,"feed_id":"` + feed + `","freq_hz":700,"air_ms":1765360000000,"sent_wall_ms":1765360000001}
{"i":0,"feed_id":"other","freq_hz":700,"air_ms":1765360000000,"sent_wall_ms":1765360000001}

{"i":2,"feed_id":"` + feed + `","freq_h`
	recs, err := Read(strings.NewReader(log), feed)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 || recs[0].I != 0 || recs[1].I != 1 || recs[1].FreqHz != 850 {
		t.Fatalf("records %+v", recs)
	}
	if all, _ := Read(strings.NewReader(log), ""); len(all) != 3 {
		t.Fatalf("unfiltered: %d records", len(all))
	}
	if _, err := Read(strings.NewReader("garbage\n"+`{"i":0,"freq_hz":700,"air_ms":1}`+"\n"), ""); err == nil {
		t.Error("corrupt line in the middle: no error")
	}
	if _, err := Read(strings.NewReader(`{"i":0}`+"\n"), ""); err == nil {
		t.Error("record without air_ms: no error")
	}
}

func TestMatch(t *testing.T) {
	// Beeps every 5 s; beep 8 reuses beep 0's frequency 40 s later.
	var recs []Record
	for i := range 10 {
		recs = append(recs, rec(i, int64(i)*5000))
	}
	heard := []Heard{
		{FreqHz: 700, Ear: t0.Add(1800 * time.Millisecond), Media: time.Duration(t0.UnixMilli()+400) * time.Millisecond}, // beep 0
		{FreqHz: 850, Ear: t0.Add(5000*time.Millisecond + 2100*time.Millisecond)},                                        // beep 1
		{FreqHz: 700, Ear: t0.Add(40000*time.Millisecond + 1700*time.Millisecond)},                                       // beep 8, not beep 0
		{FreqHz: 1000, Ear: t0.Add(15000*time.Millisecond + 1500*time.Millisecond)},                                      // beep 2 (1000 Hz)
		{FreqHz: 1750, Ear: t0.Add(60 * time.Second)},                                                                    // nothing near: unmatched
		{FreqHz: 850, Ear: t0.Add(5000*time.Millisecond + 2200*time.Millisecond)},                                        // duplicate of beep 1
		{FreqHz: 1150, Ear: t0.Add(15000*time.Millisecond - 10*time.Millisecond)},                                        // before beep 3 aired
	}
	res := Do(heard, recs, Options{MaxLatency: 20 * time.Second, From: t0, To: t0.Add(30 * time.Second)})
	got := map[int]float64{}
	for _, m := range res.Matched {
		got[m.I] = m.AirToEarS
	}
	want := map[int]float64{0: 1.8, 1: 2.1, 8: 1.7, 2: 6.5}
	if len(got) != len(want) {
		t.Fatalf("matched %v, want %v", got, want)
	}
	for i, w := range want {
		if math.Abs(got[i]-w) > 1e-9 {
			t.Errorf("beep %d: %.3f s, want %.3f", i, got[i], w)
		}
	}
	if res.Matched[0].MediaLagMs != 400 {
		t.Errorf("media lag %d, want 400", res.Matched[0].MediaLagMs)
	}
	if len(res.Unmatched) != 3 {
		t.Errorf("unmatched %+v", res.Unmatched)
	}
	// Expected window [0, 30 s]: beeps 3, 4, 5, 6 were never heard; 7 and 9 are outside it.
	var missed []int
	for _, r := range res.Missed {
		missed = append(missed, r.I)
	}
	if len(missed) != 4 || missed[0] != 3 || missed[3] != 6 {
		t.Errorf("missed %v", missed)
	}
	lat := res.Latencies()
	if len(lat) != 8 || !math.IsInf(lat[7], 1) {
		t.Errorf("latencies %v", lat)
	}
}

package adsb

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/squelch/squelch/services/edge/internal/config"
)

const doc = `{"now": 1765360000.5, "messages": 1234, "aircraft": [
 {"hex":"a4c2f1","type":"adsb_icao","flight":"UAL574  ","alt_baro":1500,"gs":142.3,"track":284.1,"baro_rate":-704,"squawk":"4521","lat":37.61,"lon":-122.35,"seen_pos":0.5,"seen":0.1},
 {"hex":"a1f07c","flight":"ASA331","alt_baro":"ground","gs":12,"lat":37.62,"lon":-122.38,"seen_pos":1.0},
 {"hex":"~2a1b3c","type":"tisb_other","lat":37.5,"lon":-122.3,"seen_pos":0.2},
 {"hex":"abcdef","alt_baro":3000,"seen":0.3},
 {"hex":"c0ffee","alt_baro":3000,"lat":37.5,"lon":-122.3,"seen_pos":45},
 {"hex":"A9E3B2","altitude":3800,"speed":250,"vert_rate":1024,"lat":37.4,"lon":-122.2,"seen_pos":0}
]}`

func TestParseReadsbJSON(t *testing.T) {
	msgs, err := Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 3 {
		t.Fatalf("%d messages, want 3 (TIS-B, no-position and stale entries dropped)", len(msgs))
	}
	u := msgs[0]
	if u.Icao24 != "a4c2f1" || *u.Callsign != "UAL574" || *u.AltFt != 1500 || *u.VrateFpm != -704 || *u.Squawk != "4521" || u.TsMs != 1765360000000 || u.OnGround {
		t.Fatalf("UAL574: %+v", u)
	}
	if g := msgs[1]; !g.OnGround || g.AltFt != nil {
		t.Fatalf("on ground: %+v", g)
	}
	if o := msgs[2]; o.Icao24 != "a9e3b2" || *o.AltFt != 3800 || *o.GsKt != 250 || *o.VrateFpm != 1024 {
		t.Fatalf("dump1090 fields: %+v", o)
	}
	if _, err := Parse([]byte(`{"aircraft":[]}`)); err == nil {
		t.Fatal("document without now accepted")
	}
}

func TestPollerSendsOnlyNewPositions(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Write([]byte(doc))
	}))
	defer srv.Close()
	p := NewPoller(config.ADSB{URL: srv.URL, PollMs: 1000})
	first, err := p.Poll(context.Background())
	if err != nil || len(first) != 3 {
		t.Fatalf("first poll: %d %v", len(first), err)
	}
	again, err := p.Poll(context.Background())
	if err != nil || len(again) != 0 {
		t.Fatalf("unchanged positions resent: %d %v", len(again), err)
	}
}

package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/squelch/squelch/tools/simulator/internal/scenario"
	"github.com/squelch/squelch/tools/simulator/internal/timeline"
)

// Raw input mode stands in for the radio hardware in front of the edge daemon (WP4):
//
//   - one TCP stream per feed of signed 16-bit little-endian PCM, 16 kHz mono, paced in real time,
//     like `rtl_fm -M am -s 16k` output with the squelch disabled (idle hiss, then the call);
//   - GET /data/aircraft.json in readsb's JSON format.
//
// Idle frequency: hiss at about -50 dBFS RMS. Carrier: the rendered transmission (about -12 dBFS)
// or, for a stuck carrier, continuous loud noise for the full fault duration (the edge must
// force a re-squelch after 60 s itself).

const chunkSamples = 320 // 20 ms

type segment struct {
	from int64 // ms
	pcm  []int16
	loop bool  // stuck carrier: repeat pcm until to
	to   int64 // ms (loop only)
}

type rawFeed struct {
	label    string
	segments []segment
	mu       sync.Mutex
	clients  map[chan []byte]struct{}
}

func (f *rawFeed) sample(rng *rand.Rand, t int64, i int) int16 {
	for _, s := range f.segments {
		end := s.from + int64(len(s.pcm))*1000/16000
		if s.loop {
			end = s.to
		}
		if t >= s.from && t < end {
			idx := int((t-s.from)*16) + i
			if s.loop {
				idx %= len(s.pcm)
			}
			if idx < len(s.pcm) {
				return s.pcm[idx]
			}
		}
	}
	return int16(rng.NormFloat64() * 0.0032 * math.MaxInt16) // -50 dBFS hiss
}

func (f *rawFeed) broadcast(b []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for c := range f.clients {
		select {
		case c <- b:
		default: // slow reader: drop the chunk, like a real pipe overrun
		}
	}
}

func (f *rawFeed) subscribe() (chan []byte, func()) {
	c := make(chan []byte, 256)
	f.mu.Lock()
	f.clients[c] = struct{}{}
	f.mu.Unlock()
	return c, func() {
		f.mu.Lock()
		delete(f.clients, c)
		f.mu.Unlock()
	}
}

func buildRawFeeds(p *prepared) map[string]*rawFeed {
	feeds := map[string]*rawFeed{}
	for _, f := range p.S.Feeds {
		feeds[f.ID] = &rawFeed{label: f.Label, clients: map[chan []byte]struct{}{}}
	}
	for _, tr := range p.TL.Truth {
		feeds[tr.FeedID].segments = append(feeds[tr.FeedID].segments, segment{from: tr.StartMs, pcm: p.Audio[tr.Tx].PCM})
	}
	for i, fl := range p.S.Faults {
		if fl.Kind != scenario.FaultStuckCarrier {
			continue
		}
		feed, _ := p.S.FeedByLabel(fl.Feed)
		feeds[feed.ID].segments = append(feeds[feed.ID].segments, segment{
			from: int64(fl.At * 1000), to: int64((fl.At + fl.DurationS) * 1000), pcm: p.Carrier[i].PCM, loop: true,
		})
	}
	return feeds
}

// runRaw serves PCM per feed on consecutive ports from pcmAddr, and readsb JSON on adsbAddr. If
// stdoutFeed is set, that feed's PCM is written to out instead (a pipe for the edge daemon).
// rawOptions configures raw mode.
type rawOptions struct {
	PCMAddr, ADSBAddr string
	StdoutFeed        string    // write this feed's PCM to Out instead of TCP
	Out               io.Writer // for StdoutFeed
	Speed             float64
	Loop              bool
	WaitClients       bool      // start the clock once every feed has a PCM client
	Truth             io.Writer // ground truth JSON lines: clock start + scenario offset (unscaled)
	Logf              func(string, ...any)
}

func runRaw(ctx context.Context, p *prepared, o rawOptions) error {
	pcmAddr, adsbAddr, stdoutFeed, out, speed, loop, logf := o.PCMAddr, o.ADSBAddr, o.StdoutFeed, o.Out, o.Speed, o.Loop, o.Logf
	feeds := buildRawFeeds(p)
	var stdoutCh chan []byte
	if stdoutFeed != "" {
		f, ok := p.S.FeedByLabel(stdoutFeed)
		if !ok {
			return fmt.Errorf("unknown feed %q", stdoutFeed)
		}
		var cancel func()
		stdoutCh, cancel = feeds[f.ID].subscribe()
		defer cancel()
	} else {
		host, port, err := net.SplitHostPort(pcmAddr)
		if err != nil {
			return err
		}
		var base int
		if _, err := fmt.Sscan(port, &base); err != nil {
			return err
		}
		for i, f := range p.S.Feeds {
			addr := net.JoinHostPort(host, fmt.Sprint(base+i))
			if base == 0 { // port 0: every feed takes its own free port (tests read the log line)
				addr = net.JoinHostPort(host, "0")
			}
			ln, err := net.Listen("tcp", addr)
			if err != nil {
				return err
			}
			defer ln.Close()
			logf("raw: %-18s %6.3f MHz  pcm s16le 16k mono  tcp://%s", f.Label, float64(f.FrequencyKHz)/1000, ln.Addr())
			go servePCM(ctx, ln, feeds[f.ID])
		}
	}

	// Bind ADS-B before waiting so its address is logged up front (port 0 picks a free port).
	var adsbLn net.Listener
	if adsbAddr != "" {
		var err error
		if adsbLn, err = net.Listen("tcp", adsbAddr); err != nil {
			return err
		}
		defer adsbLn.Close()
		logf("raw: ADS-B readsb JSON  http://%s/data/aircraft.json", adsbLn.Addr())
	}

	if o.WaitClients && stdoutFeed == "" {
		logf("raw: waiting for a client on every feed")
		for !allSubscribed(feeds) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(5 * time.Millisecond):
			}
		}
	}
	start := time.Now()
	if o.Truth != nil {
		enc := json.NewEncoder(o.Truth)
		for _, t := range p.TL.Truth {
			// Clock start + scenario offset, unscaled: the time a receiver that stamps audio by sample
			// count (as the edge daemon does) reports, whatever --speed is.
			t.StartMs += start.UnixMilli()
			t.EndMs += start.UnixMilli()
			if err := enc.Encode(struct {
				Scenario string `json:"scenario"`
				timeline.Truth
			}{p.S.Name, t}); err != nil {
				return err
			}
		}
	}
	scenarioMs := func() int64 {
		ms := int64(float64(time.Since(start).Milliseconds()) * speed)
		if loop {
			ms %= p.TL.DurationMs
		}
		return ms
	}
	if adsbLn != nil {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /data/aircraft.json", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(readsbJSON(p.S, scenarioMs()))
		})
		srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
		go func() { _ = srv.Serve(adsbLn) }()
		defer srv.Close()
	}

	rng := rand.New(rand.NewSource(1))
	tick := time.NewTicker(time.Duration(float64(20*time.Millisecond) / speed))
	defer tick.Stop()
	for chunk := int64(0); ; chunk++ {
		t := chunk * 20
		if loop {
			t %= p.TL.DurationMs
		} else if t >= p.TL.DurationMs {
			return nil
		}
		for _, f := range feeds {
			b := make([]byte, chunkSamples*2)
			for i := 0; i < chunkSamples; i++ {
				binary.LittleEndian.PutUint16(b[2*i:], uint16(f.sample(rng, t, i)))
			}
			f.broadcast(b)
		}
		if stdoutCh != nil {
			for len(stdoutCh) > 0 {
				if _, err := out.Write(<-stdoutCh); err != nil {
					return err
				}
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

func allSubscribed(feeds map[string]*rawFeed) bool {
	for _, f := range feeds {
		f.mu.Lock()
		n := len(f.clients)
		f.mu.Unlock()
		if n == 0 {
			return false
		}
	}
	return true
}

func servePCM(ctx context.Context, ln net.Listener, f *rawFeed) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			ch, cancel := f.subscribe()
			defer cancel()
			for {
				select {
				case <-ctx.Done():
					return
				case b := <-ch:
					if _, err := c.Write(b); err != nil {
						return
					}
				}
			}
		}()
	}
}

// readsbJSON mirrors the fields of readsb's aircraft.json that the edge daemon consumes.
func readsbJSON(s *scenario.Scenario, t int64) map[string]any {
	var list []map[string]any
	for _, m := range timeline.PositionsAt(s, t) {
		a := map[string]any{"hex": m.Icao24, "lat": m.Lat, "lon": m.Lon, "seen": 0.1, "seen_pos": 0.2, "type": "adsb_icao"}
		if m.Callsign != nil {
			a["flight"] = fmt.Sprintf("%-8s", *m.Callsign)
		}
		if m.OnGround {
			a["alt_baro"] = "ground"
		} else if m.AltFt != nil {
			a["alt_baro"] = *m.AltFt
		}
		if m.GsKt != nil {
			a["gs"] = *m.GsKt
		}
		if m.TrackDeg != nil {
			a["track"] = *m.TrackDeg
		}
		if m.VrateFpm != nil {
			a["baro_rate"] = *m.VrateFpm
		}
		if m.Squawk != nil {
			a["squawk"] = *m.Squawk
			if *m.Squawk == "7700" {
				a["emergency"] = "general"
			}
		}
		list = append(list, a)
	}
	if list == nil {
		list = []map[string]any{}
	}
	return map[string]any{"now": float64(time.Now().UnixMilli()) / 1000, "messages": len(list) * 10, "aircraft": list}
}

package sink

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/squelch/squelch/packages/edgekit/devpki"
	"github.com/squelch/squelch/packages/edgekit/oggopus"
	"github.com/squelch/squelch/packages/edgekit/proto"
)

type client struct {
	t    *testing.T
	conn *websocket.Conn
	enc  proto.Encoding
	http *http.Client
}

func dial(t *testing.T, s *Server, enc proto.Encoding) *client {
	t.Helper()
	tlsCfg := devpki.ClientTLS("ksfo-sim-01")
	tlsCfg.ServerName = "localhost"
	hc := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsCfg}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, s.URL()+"?enc="+enc.String(), &websocket.DialOptions{HTTPClient: hc})
	if err != nil {
		t.Fatal(err)
	}
	return &client{t: t, conn: conn, enc: enc, http: hc}
}

func (c *client) send(f proto.Frame) {
	c.t.Helper()
	data, text, err := proto.Encode(f, c.enc)
	if err != nil {
		c.t.Fatal(err)
	}
	typ := websocket.MessageBinary
	if text {
		typ = websocket.MessageText
	}
	if err := c.conn.Write(context.Background(), typ, data); err != nil {
		c.t.Fatal(err)
	}
}

func (c *client) recv() proto.Frame {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	typ, data, err := c.conn.Read(ctx)
	if err != nil {
		c.t.Fatal(err)
	}
	f, err := proto.Decode(data, typ == websocket.MessageText)
	if err != nil {
		c.t.Fatal(err)
	}
	return f
}

func (c *client) recvType(want proto.Type) proto.Frame {
	c.t.Helper()
	for i := 0; i < 20; i++ {
		if f := c.recv(); f.FrameType() == want {
			return f
		}
	}
	c.t.Fatalf("never received %s", want.Name())
	return nil
}

func eventually(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met")
}

func TestFullSessionBothEncodings(t *testing.T) {
	for _, enc := range []proto.Encoding{proto.CBOR, proto.JSON} {
		t.Run(enc.String(), func(t *testing.T) {
			s, err := Start(Config{AckInterval: 50 * time.Millisecond})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			c := dial(t, s, enc)
			c.send(proto.Hello{ReceiverID: "r1", FWVersion: "test", Feeds: []proto.HelloFeed{{FeedID: "f1", FrequencyKHz: 120500}}, ClockSource: "ntp"})
			if w := c.recv(); w.FrameType() != proto.TypeWelcome {
				t.Fatalf("want welcome, got %s", w.FrameType().Name())
			}
			c.send(proto.CarrierOpen{FeedID: "f1", TsMs: 1000})
			for _, seq := range []uint32{10, 11, 14} { // 2 frames missing
				c.send(proto.Audio{FeedID: "f1", Seq: seq, StartTsMs: 1000 + int64(seq)*20, Opus: []byte{0xfc}})
			}
			c.send(proto.CarrierClose{FeedID: "f1", TsMs: 1400, Reason: proto.CloseForcedResquelch})
			c.send(proto.Health{Feeds: []proto.HealthFeed{{FeedID: "f1", SquelchDuty: 1, StuckSquelch: true}}})
			sq, cs, alt := "7700", "UAL574", 1500
			c.send(proto.ADSB{Messages: []proto.ADSBMessage{{Icao24: "a4c2f1", Squawk: &sq, Callsign: &cs, AltFt: &alt}}})
			if a := c.recvType(proto.TypeAck).(*proto.Ack); a.ThroughSeq != 14 {
				t.Fatalf("ack through %d", a.ThroughSeq)
			}

			c.send(proto.BackfillOffer{Ranges: []proto.BackfillRange{{FeedID: "f1", FromMs: 500, ToMs: 900}}})
			rq := c.recvType(proto.TypeBackfillRequest).(*proto.BackfillRequest)
			file, _ := oggopus.Encode([][]byte{{0xfc}, {0xfc}}, 1, oggopus.Head{Channels: 1, InputSampleRate: 16000})
			req, _ := http.NewRequest(http.MethodPut, rq.PutURL, bytes.NewReader(file))
			resp, err := c.http.Do(req)
			if err != nil || resp.StatusCode != 200 {
				t.Fatalf("upload: %v %v", err, resp)
			}
			sum := sha256.Sum256(file)
			c.send(proto.BackfillDone{UploadID: rq.UploadID, FeedID: "f1", FromMs: 500, ToMs: 900, Bytes: int64(len(file)), SHA256: hex.EncodeToString(sum[:])})

			eventually(t, func() bool { r := s.Report(); return len(r.Backfills) == 1 && r.Backfills[0].Done })
			r := s.Report()
			if v := r.Violations(); len(v) != 0 {
				t.Fatalf("violations: %v", v)
			}
			f := r.Feed("f1")
			if f.AudioFrames != 3 || f.SeqGapFrames != 2 || len(f.Transmissions) != 1 || f.ForcedResquelch != 1 || !f.StuckReported {
				t.Fatalf("feed stats %+v", f)
			}
			if a := r.Aircraft()["a4c2f1"]; a.Callsign != "UAL574" || len(a.Squawks) != 1 {
				t.Fatalf("aircraft %+v", a)
			}
			if b := r.Backfills[0]; !b.Verified || b.Packets != 2 {
				t.Fatalf("backfill %+v", b)
			}
		})
	}
}

func TestProtocolViolationsAreRecorded(t *testing.T) {
	s, err := Start(Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := dial(t, s, proto.CBOR)
	c.send(proto.Hello{ReceiverID: "r1", Feeds: []proto.HelloFeed{{FeedID: "f1"}}})
	c.recv()
	c.send(proto.Audio{FeedID: "f1", Seq: 1, Opus: []byte{1}})         // outside carrier
	c.send(proto.CarrierOpen{FeedID: "undeclared", TsMs: 1})           // undeclared feed
	c.send(proto.CarrierClose{FeedID: "f1", TsMs: 2})                  // close without open
	c.send(proto.ADSB{Messages: []proto.ADSBMessage{{Icao24: "XYZ"}}}) // bad icao
	eventually(t, func() bool { return len(s.Report().Violations()) >= 4 })
}

func TestRejectsMissingClientCert(t *testing.T) {
	s, err := Start(Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tlsCfg := devpki.ClientTLS("ksfo-sim-01")
	tlsCfg.Certificates = nil
	tlsCfg.ServerName = "localhost"
	hc := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsCfg}}
	if _, _, err := websocket.Dial(context.Background(), s.URL(), &websocket.DialOptions{HTTPClient: hc}); err == nil {
		t.Fatal("dial without client cert succeeded")
	}
}

func TestUnknownFingerprintRejected(t *testing.T) {
	s, err := Start(Config{AllowedFingerprints: map[string]string{"deadbeef": "r1"}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tlsCfg := devpki.ClientTLS("ksfo-sim-01")
	tlsCfg.ServerName = "localhost"
	hc := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsCfg}}
	if _, _, err := websocket.Dial(context.Background(), s.URL(), &websocket.DialOptions{HTTPClient: hc}); err == nil {
		t.Fatal("dial with unlisted fingerprint succeeded")
	}
}

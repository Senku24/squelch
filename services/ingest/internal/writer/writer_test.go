package writer

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	"github.com/squelch/squelch/packages/edgekit/backfill"
	"github.com/squelch/squelch/services/ingest/internal/bus"
	"github.com/squelch/squelch/services/ingest/internal/objstore"
	"github.com/squelch/squelch/services/ingest/internal/store"
)

const feed = "30000000-0000-7000-8000-000000000001"

func frames(seq uint32, startMs int64, n int) []backfill.Frame {
	out := make([]backfill.Frame, n)
	for i := range out {
		out[i] = backfill.Frame{Seq: seq + uint32(i), StartMs: startMs + int64(i)*backfill.FrameMs, Opus: []byte{0xf8, byte(i)}}
	}
	return out
}

func setup(t *testing.T) (*Writer, *store.Mem, *objstore.Mem, *bus.Mem, *bus.Publisher) {
	st, obj, bm := store.NewMem(), objstore.NewMem(), &bus.Mem{}
	pub := bus.NewPublisher(bm, 100, nil)
	w := New(st, obj, pub, nil, nil)
	w.MinRetry = time.Millisecond
	t.Cleanup(func() { w.Close(time.Second); pub.Close(time.Second) })
	return w, st, obj, bm, pub
}

func submitWait(t *testing.T, w *Writer, j Job) ([]store.Transmission, error) {
	t.Helper()
	type res struct {
		tx  []store.Transmission
		err error
	}
	ch := make(chan res, 1)
	j.Done = func(tx []store.Transmission, err error) { ch <- res{tx, err} }
	if err := w.Submit(j); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-ch:
		return r.tx, r.err
	case <-time.After(10 * time.Second):
		t.Fatal("job did not finish")
		return nil, nil
	}
}

func TestTxIDAndObjectKey(t *testing.T) {
	id := TxID(feed, 1765300000000)
	if len(id) != 32 || id != TxID(feed, 1765300000000) || id == TxID(feed, 1765300000020) {
		t.Fatalf("TxID not deterministic/unique: %s", id)
	}
	if k := ObjectKey(feed, id, 1765300000000); k != "audio/"+feed+"/2025/12/09/"+id+".ogg" {
		t.Fatalf("key = %s", k)
	}
}

func TestStoreAppliesClockOffsetAndPublishes(t *testing.T) {
	w, st, obj, bm, _ := setup(t)
	tx, err := submitWait(t, w, Job{FeedID: feed, TraceID: "0123456789abcdef0123456789abcdef", Source: Live, ClockOffsetMs: 250, Frames: frames(10, 10_000, 25)})
	if err != nil || len(tx) != 1 {
		t.Fatalf("store: %v %v", tx, err)
	}
	got := st.List(feed)[0]
	if got.StartMs != 9_750 || got.EndMs != 10_250 || got.Frames != 25 || got.ClockOffsetMs != 250 || got.Source != Live {
		t.Fatalf("row = %+v", got)
	}
	data, ok := obj.Object(ObjectKey(feed, got.ID, got.StartMs))
	if !ok {
		t.Fatal("object missing")
	}
	fid, runs, err := backfill.Parse(data)
	if err != nil || fid != feed || len(runs) != 1 || runs[0].StartMs != 9_750 || runs[0].FirstSeq != 10 || len(runs[0].Packets) != 25 {
		t.Fatalf("stored ogg: %s %+v %v", fid, runs, err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for len(bm.Topic(bus.TopicTransmissionsClosed)) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	msgs := bm.Topic(bus.TopicTransmissionsClosed)
	if len(msgs) != 1 {
		t.Fatalf("messages = %d", len(msgs))
	}
	assertSameKeys(t, msgs[0].Value)
	var c Closed
	_ = json.Unmarshal(msgs[0].Value, &c)
	if c.StartTs != "1970-01-01T00:00:09.750Z" || c.EndTs != "1970-01-01T00:00:10.250Z" || c.AudioURI != got.AudioURI {
		t.Fatalf("payload = %+v", c)
	}
}

// assertSameKeys checks the payload has exactly the example contract's keys.
func assertSameKeys(t *testing.T, payload []byte) {
	t.Helper()
	ex, err := os.ReadFile("../../../../contracts/examples/topics/transmissions.closed.json")
	if err != nil {
		t.Fatal(err)
	}
	keys := func(b []byte) []string {
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		var out []string
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	if a, b := keys(payload), keys(ex); !reflect.DeepEqual(a, b) {
		t.Fatalf("keys %v, contract %v", a, b)
	}
}

func TestIdempotentRewrite(t *testing.T) {
	w, st, _, bm, _ := setup(t)
	j := Job{FeedID: feed, Source: Backfill, Frames: frames(0, 50_000, 10)}
	if _, err := submitWait(t, w, j); err != nil {
		t.Fatal(err)
	}
	if _, err := submitWait(t, w, j); err != nil {
		t.Fatal(err)
	}
	if n := len(st.List(feed)); n != 1 {
		t.Fatalf("rows = %d, want 1", n)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(bm.Topic(bus.TopicTransmissionsClosed)) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := len(bm.Topic(bus.TopicTransmissionsClosed)); n != 2 {
		t.Fatalf("published %d, want 2 (always publish; consumers are idempotent)", n)
	}
}

func TestSplitsOnDiscontinuity(t *testing.T) {
	w, st, _, _, _ := setup(t)
	fr := append(frames(0, 0, 10), frames(20, 400, 10)...) // seq and time gap
	tx, err := submitWait(t, w, Job{FeedID: feed, Source: Live, TraceID: "aa", Frames: fr})
	if err != nil || len(tx) != 2 || len(st.List(feed)) != 2 {
		t.Fatalf("pieces: %d %v", len(tx), err)
	}
	if tx[0].TraceID == tx[1].TraceID {
		t.Fatal("pieces share a trace id")
	}
}

func TestRetriesThenFails(t *testing.T) {
	w, st, obj, _, _ := setup(t)
	var calls atomic.Int32
	obj.Fail = func(string) error {
		if calls.Add(1) < 3 {
			return errors.New("transient")
		}
		return nil
	}
	if _, err := submitWait(t, w, Job{FeedID: feed, Source: Live, Frames: frames(0, 0, 5)}); err != nil {
		t.Fatalf("transient failures should be retried: %v", err)
	}
	obj.Fail = func(string) error { return errors.New("down") }
	w.Retries = 2
	if _, err := submitWait(t, w, Job{FeedID: feed, Source: Live, Frames: frames(100, 10_000, 5)}); err == nil {
		t.Fatal("want an error after retries")
	}
	if n := len(st.List(feed)); n != 1 {
		t.Fatalf("rows = %d", n)
	}
}

func TestFlushOrdersAfterQueuedJobs(t *testing.T) {
	w, st, _, _, _ := setup(t)
	for i := range 5 {
		if err := w.Submit(Job{FeedID: feed, Source: Live, Frames: frames(uint32(i*100), int64(i)*10_000, 5)}); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := w.Flush(ctx, feed); err != nil {
		t.Fatal(err)
	}
	if n := len(st.List(feed)); n != 5 {
		t.Fatalf("rows after flush = %d, want 5", n)
	}
}

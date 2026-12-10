package livestream

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	recs := []Record{
		{Kind: Open, TsMs: 1_800_000_000_000, Payload: []byte("4bf92f3577b34da6a3ce929d0e0e4736")},
		{Kind: Audio, Seq: 7, TsMs: 1_800_000_000_000, Payload: []byte{0xf8, 1, 2}},
		{Kind: Close, TsMs: 1_800_000_000_020, Payload: []byte("squelch")},
		{Kind: Heartbeat, TsMs: -1},
	}
	var b []byte
	for _, r := range recs {
		var err error
		if b, err = AppendRecord(b, r); err != nil {
			t.Fatal(err)
		}
	}
	rd := NewReader(bytes.NewReader(b))
	for i, want := range recs {
		got, err := rd.Next()
		if err != nil {
			t.Fatal(err)
		}
		if got.Kind != want.Kind || got.Seq != want.Seq || got.TsMs != want.TsMs || !bytes.Equal(got.Payload, want.Payload) {
			t.Fatalf("record %d: %+v, want %+v", i, got, want)
		}
	}
	if _, err := rd.Next(); err != io.EOF {
		t.Fatalf("end: %v", err)
	}
	if _, err := NewReader(bytes.NewReader(b[:len(b)-1])).Next(); err != nil {
		t.Fatal("first record should still read")
	}
	if _, err := NewReader(bytes.NewReader(b[:20])).Next(); err != io.ErrUnexpectedEOF { // mid-payload
		t.Fatalf("truncated: %v", err)
	}
	if _, err := NewReader(bytes.NewReader(make([]byte, 15))).Next(); err == nil {
		t.Fatal("kind 0 accepted")
	}
	if _, err := AppendRecord(nil, Record{Kind: Audio, Payload: make([]byte, MaxPayload+1)}); err == nil {
		t.Fatal("oversized payload accepted")
	}
}

func TestDial(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("Authorization") != "Bearer tok":
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == Path("other"):
			w.WriteHeader(http.StatusConflict)
		case r.URL.Path == Path("f1"):
			lw := NewWriter(w)
			_ = lw.Write(Record{Kind: Heartbeat, TsMs: 1}, Record{Kind: Audio, Seq: 1, TsMs: 2, Payload: []byte{1}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	rd, c, err := Dial(ctx, nil, srv.URL+"/", "f1", "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, k := range []Kind{Heartbeat, Audio} {
		r, err := rd.Next()
		if err != nil || r.Kind != k {
			t.Fatalf("got %+v %v, want %s", r, err, k)
		}
	}
	if _, _, err := Dial(ctx, nil, srv.URL, "other", "tok"); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("not owner: %v", err)
	}
	if _, _, err := Dial(ctx, nil, srv.URL, "f1", "bad"); err == nil {
		t.Fatal("bad token accepted")
	}
}

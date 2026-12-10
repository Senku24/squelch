// Package livestream is the internal ingest → relay live frame stream (contracts/relay.md §2):
// length-prefixed big-endian records over a long-lived HTTP response.
package livestream

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ContentType of the stream body.
const ContentType = "application/vnd.squelch.live"

// Path is the stream path for a feed.
func Path(feedID string) string { return "/internal/v1/feeds/" + feedID + "/live" }

// Kind is a record kind.
type Kind uint8

const (
	Open      Kind = 1
	Audio     Kind = 2
	Close     Kind = 3
	Heartbeat Kind = 4
)

func (k Kind) String() string {
	switch k {
	case Open:
		return "open"
	case Audio:
		return "audio"
	case Close:
		return "close"
	case Heartbeat:
		return "heartbeat"
	}
	return fmt.Sprintf("kind(%d)", uint8(k))
}

const headerSize = 1 + 4 + 8 + 2

// MaxPayload is the largest payload a record can carry.
const MaxPayload = 1<<16 - 1

// Record is one stream record.
type Record struct {
	Kind    Kind
	Seq     uint32
	TsMs    int64
	Payload []byte // opus (audio), trace_id (open), reason (close)
}

// AppendRecord appends the wire form of r to b.
func AppendRecord(b []byte, r Record) ([]byte, error) {
	if len(r.Payload) > MaxPayload {
		return b, fmt.Errorf("livestream: payload %d bytes exceeds %d", len(r.Payload), MaxPayload)
	}
	var h [headerSize]byte
	h[0] = byte(r.Kind)
	binary.BigEndian.PutUint32(h[1:], r.Seq)
	binary.BigEndian.PutUint64(h[5:], uint64(r.TsMs))
	binary.BigEndian.PutUint16(h[13:], uint16(len(r.Payload)))
	return append(append(b, h[:]...), r.Payload...), nil
}

// Reader decodes records.
type Reader struct{ r *bufio.Reader }

// NewReader wraps r.
func NewReader(r io.Reader) *Reader { return &Reader{r: bufio.NewReaderSize(r, 32<<10)} }

// Next returns the next record. io.EOF at a record boundary; io.ErrUnexpectedEOF mid-record.
func (r *Reader) Next() (Record, error) {
	var h [headerSize]byte
	if _, err := io.ReadFull(r.r, h[:]); err != nil {
		return Record{}, err
	}
	rec := Record{Kind: Kind(h[0]), Seq: binary.BigEndian.Uint32(h[1:]), TsMs: int64(binary.BigEndian.Uint64(h[5:]))}
	if rec.Kind < Open || rec.Kind > Heartbeat {
		return Record{}, fmt.Errorf("livestream: unknown record kind %d", h[0])
	}
	if n := binary.BigEndian.Uint16(h[13:]); n > 0 {
		rec.Payload = make([]byte, n)
		if _, err := io.ReadFull(r.r, rec.Payload); err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return Record{}, err
		}
	}
	return rec, nil
}

// ---- client

// ErrNotOwner is returned when the instance does not own the feed (409).
var ErrNotOwner = errors.New("livestream: instance does not own the feed")

// Dial opens the stream for feedID at baseURL (lease live_url). The caller reads records from the
// returned Reader and closes the body (or cancels ctx) to stop.
func Dial(ctx context.Context, client *http.Client, baseURL, feedID, token string) (*Reader, io.Closer, error) {
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+Path(feedID), nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", ContentType)
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	switch resp.StatusCode {
	case http.StatusOK:
		return NewReader(resp.Body), resp.Body, nil
	case http.StatusConflict:
		resp.Body.Close()
		return nil, nil, ErrNotOwner
	default:
		resp.Body.Close()
		return nil, nil, fmt.Errorf("livestream: %s: HTTP %d", feedID, resp.StatusCode)
	}
}

// ---- server

// Writer writes records to an HTTP response and flushes after each batch.
type Writer struct {
	w   io.Writer
	f   http.Flusher
	buf []byte
}

// NewWriter prepares w for streaming (sets headers, writes 200).
func NewWriter(w http.ResponseWriter) *Writer {
	w.Header().Set("Content-Type", ContentType)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	f, _ := w.(http.Flusher)
	return &Writer{w: w, f: f}
}

// Write writes and flushes records.
func (w *Writer) Write(recs ...Record) error {
	w.buf = w.buf[:0]
	var err error
	for _, r := range recs {
		if w.buf, err = AppendRecord(w.buf, r); err != nil {
			return err
		}
	}
	if _, err := w.w.Write(w.buf); err != nil {
		return err
	}
	if w.f != nil {
		w.f.Flush()
	}
	return nil
}

// HeartbeatInterval is how often a quiet stream sends a heartbeat; ReadTimeout is how long a
// client waits for any record before reconnecting.
const (
	HeartbeatInterval = time.Second
	ReadTimeout       = 3 * time.Second
)

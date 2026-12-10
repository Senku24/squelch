// Package oggopus reads and writes Ogg Opus files (RFC 7845) as sequences of raw Opus packets.
// It is used for backfill uploads (edge), archive objects (ingest) and simulator audio.
package oggopus

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

// PacketSamples48k is the granule increment of one 20 ms Opus packet (granules are always 48 kHz).
const PacketSamples48k = 960

// DefaultPreSkip is the encoder delay libopus reports at 48 kHz.
const DefaultPreSkip = 312

var crcTable = func() [256]uint32 {
	var t [256]uint32
	for i := range t {
		r := uint32(i) << 24
		for j := 0; j < 8; j++ {
			if r&0x80000000 != 0 {
				r = r<<1 ^ 0x04c11db7
			} else {
				r <<= 1
			}
		}
		t[i] = r
	}
	return t
}()

func crc(b []byte) uint32 {
	var c uint32
	for _, x := range b {
		c = c<<8 ^ crcTable[byte(c>>24)^x]
	}
	return c
}

// Head is the OpusHead identification header.
type Head struct {
	Channels        uint8
	PreSkip         uint16
	InputSampleRate uint32
}

// Writer writes 20 ms Opus packets into an Ogg Opus stream.
type Writer struct {
	w        io.Writer
	serial   uint32
	seq      uint32
	granule  uint64
	pending  [][]byte
	perPage  int
	started  bool
	finished bool
}

// NewWriter writes the OpusHead and OpusTags pages. perPage packets are grouped per page (0 = 50, i.e. 1 s).
func NewWriter(w io.Writer, serial uint32, head Head, perPage int) (*Writer, error) {
	return NewWriterTags(w, serial, head, perPage, nil)
}

// NewWriterTags is NewWriter with user comments ("KEY=value") in OpusTags. Writing several
// streams one after another (distinct serials) to the same io.Writer produces a chained file.
func NewWriterTags(w io.Writer, serial uint32, head Head, perPage int, comments []string) (*Writer, error) {
	if perPage <= 0 {
		perPage = 50
	}
	if head.Channels == 0 {
		head.Channels = 1
	}
	ow := &Writer{w: w, serial: serial, perPage: perPage}
	idh := make([]byte, 19)
	copy(idh, "OpusHead")
	idh[8] = 1
	idh[9] = head.Channels
	binary.LittleEndian.PutUint16(idh[10:], head.PreSkip)
	binary.LittleEndian.PutUint32(idh[12:], head.InputSampleRate)
	if err := ow.page([][]byte{idh}, 0x02, 0); err != nil {
		return nil, err
	}
	vendor := "squelch-edgekit"
	var tags bytes.Buffer
	tags.WriteString("OpusTags")
	_ = binary.Write(&tags, binary.LittleEndian, uint32(len(vendor)))
	tags.WriteString(vendor)
	_ = binary.Write(&tags, binary.LittleEndian, uint32(len(comments)))
	for _, c := range comments {
		_ = binary.Write(&tags, binary.LittleEndian, uint32(len(c)))
		tags.WriteString(c)
	}
	if tags.Len() > 255*255 {
		return nil, errors.New("oggopus: OpusTags too large")
	}
	if err := ow.page([][]byte{tags.Bytes()}, 0, 0); err != nil {
		return nil, err
	}
	ow.started = true
	return ow, nil
}

// WritePacket queues one 20 ms packet.
func (w *Writer) WritePacket(p []byte) error {
	if w.finished {
		return errors.New("oggopus: write after Close")
	}
	if len(p) == 0 || len(p) > 255*255 {
		return fmt.Errorf("oggopus: packet size %d out of range", len(p))
	}
	w.pending = append(w.pending, append([]byte(nil), p...))
	w.granule += PacketSamples48k
	if len(w.pending) >= w.perPage {
		return w.flush(0)
	}
	return nil
}

// Close writes the final page with the end-of-stream flag.
func (w *Writer) Close() error {
	if w.finished {
		return nil
	}
	w.finished = true
	return w.flush(0x04)
}

func (w *Writer) flush(flags byte) error {
	pk := w.pending
	w.pending = nil
	return w.page(pk, flags, w.granule)
}

func (w *Writer) page(packets [][]byte, flags byte, granule uint64) error {
	var lacing []byte
	var body bytes.Buffer
	for _, p := range packets {
		n := len(p)
		for n >= 255 {
			lacing = append(lacing, 255)
			n -= 255
		}
		lacing = append(lacing, byte(n))
		body.Write(p)
	}
	if len(lacing) > 255 {
		return fmt.Errorf("oggopus: page needs %d lacing values; lower perPage", len(lacing))
	}
	hdr := make([]byte, 27, 27+len(lacing))
	copy(hdr, "OggS")
	hdr[5] = flags
	binary.LittleEndian.PutUint64(hdr[6:], granule)
	binary.LittleEndian.PutUint32(hdr[14:], w.serial)
	binary.LittleEndian.PutUint32(hdr[18:], w.seq)
	hdr[26] = byte(len(lacing))
	hdr = append(hdr, lacing...)
	page := append(hdr, body.Bytes()...)
	binary.LittleEndian.PutUint32(page[22:], crc(page))
	w.seq++
	_, err := w.w.Write(page)
	return err
}

// Encode is a convenience that writes packets to a complete Ogg Opus file in memory.
func Encode(packets [][]byte, serial uint32, head Head) ([]byte, error) {
	var buf bytes.Buffer
	w, err := NewWriter(&buf, serial, head, 0)
	if err != nil {
		return nil, err
	}
	for _, p := range packets {
		if err := w.WritePacket(p); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Link is one logical stream of a (possibly chained) Ogg Opus file.
type Link struct {
	Serial   uint32
	Head     Head
	Comments []string // user comments from OpusTags ("KEY=value")
	Packets  [][]byte // audio packets (headers stripped)
}

// Tag returns the value of the first comment KEY=value (key compared case-insensitively).
func (l Link) Tag(key string) (string, bool) {
	for _, c := range l.Comments {
		if k, v, ok := strings.Cut(c, "="); ok && strings.EqualFold(k, key) {
			return v, true
		}
	}
	return "", false
}

// File is a parsed Ogg Opus file.
type File struct {
	Head    Head     // of the first link
	Packets [][]byte // audio packets of all links, in order (headers stripped)
	Links   []Link
}

// ErrNotOpus is returned when a logical stream does not start with an OpusHead.
var ErrNotOpus = errors.New("oggopus: stream is not Ogg Opus")

type stream struct {
	link    *Link
	partial []byte
	n       int // packets seen, including headers
	ended   bool
}

// Read parses an Ogg Opus file, single or chained (streams one after another), verifying page
// checksums. Interleaved (multiplexed) streams are rejected.
func Read(r io.Reader) (*File, error) {
	br := bufio.NewReader(r)
	var links []*Link
	var cur *stream
	for {
		hdr := make([]byte, 27)
		if _, err := io.ReadFull(br, hdr); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("oggopus: page header: %w", err)
		}
		if string(hdr[:4]) != "OggS" {
			return nil, errors.New("oggopus: bad capture pattern")
		}
		lacing := make([]byte, hdr[26])
		if _, err := io.ReadFull(br, lacing); err != nil {
			return nil, fmt.Errorf("oggopus: lacing: %w", err)
		}
		size := 0
		for _, l := range lacing {
			size += int(l)
		}
		body := make([]byte, size)
		if _, err := io.ReadFull(br, body); err != nil {
			return nil, fmt.Errorf("oggopus: page body: %w", err)
		}
		want := binary.LittleEndian.Uint32(hdr[22:])
		check := append(append(append([]byte(nil), hdr...), lacing...), body...)
		binary.LittleEndian.PutUint32(check[22:], 0)
		if crc(check) != want {
			return nil, errors.New("oggopus: page checksum mismatch")
		}
		flags, serial := hdr[5], binary.LittleEndian.Uint32(hdr[14:])
		if flags&0x02 != 0 { // beginning of stream
			if cur != nil && !cur.ended {
				return nil, errors.New("oggopus: multiplexed streams are not supported")
			}
			cur = &stream{link: &Link{Serial: serial}}
			links = append(links, cur.link)
		}
		if cur == nil || serial != cur.link.Serial || cur.ended {
			return nil, errors.New("oggopus: page outside a stream")
		}
		off := 0
		for _, l := range lacing {
			cur.partial = append(cur.partial, body[off:off+int(l)]...)
			off += int(l)
			if l < 255 {
				if err := cur.packet(cur.partial); err != nil {
					return nil, err
				}
				cur.partial = nil
			}
		}
		if flags&0x04 != 0 {
			cur.ended = true
		}
	}
	if len(links) == 0 {
		return nil, ErrNotOpus
	}
	f := &File{Head: links[0].Head}
	for _, l := range links {
		f.Links = append(f.Links, *l)
		f.Packets = append(f.Packets, l.Packets...)
	}
	for _, l := range links {
		if l.Head.Channels == 0 {
			return nil, ErrNotOpus
		}
	}
	return f, nil
}

func (s *stream) packet(p []byte) error {
	defer func() { s.n++ }()
	switch s.n {
	case 0:
		if !bytes.HasPrefix(p, []byte("OpusHead")) || len(p) < 19 {
			return ErrNotOpus
		}
		s.link.Head = Head{Channels: p[9], PreSkip: binary.LittleEndian.Uint16(p[10:]), InputSampleRate: binary.LittleEndian.Uint32(p[12:])}
	case 1:
		if !bytes.HasPrefix(p, []byte("OpusTags")) {
			return errors.New("oggopus: missing OpusTags")
		}
		c, err := parseComments(p[8:])
		if err != nil {
			return err
		}
		s.link.Comments = c
	default:
		s.link.Packets = append(s.link.Packets, p)
	}
	return nil
}

func parseComments(b []byte) ([]string, error) {
	bad := errors.New("oggopus: malformed OpusTags")
	next := func() ([]byte, error) {
		if len(b) < 4 {
			return nil, bad
		}
		n := int(binary.LittleEndian.Uint32(b))
		if n < 0 || len(b)-4 < n {
			return nil, bad
		}
		v := b[4 : 4+n]
		b = b[4+n:]
		return v, nil
	}
	if _, err := next(); err != nil { // vendor
		return nil, err
	}
	if len(b) < 4 {
		return nil, bad
	}
	count := int(binary.LittleEndian.Uint32(b))
	b = b[4:]
	if count < 0 || count > len(b)/4 {
		return nil, bad
	}
	out := make([]string, 0, count)
	for i := 0; i < count; i++ {
		v, err := next()
		if err != nil {
			return nil, err
		}
		out = append(out, string(v))
	}
	return out, nil
}

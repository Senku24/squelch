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
	tags := make([]byte, 8+4+len(vendor)+4)
	copy(tags, "OpusTags")
	binary.LittleEndian.PutUint32(tags[8:], uint32(len(vendor)))
	copy(tags[12:], vendor)
	if err := ow.page([][]byte{tags}, 0, 0); err != nil {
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

// File is a parsed Ogg Opus stream.
type File struct {
	Head    Head
	Packets [][]byte // audio packets only (headers stripped)
}

// ErrNotOpus is returned when the first packet is not an OpusHead.
var ErrNotOpus = errors.New("oggopus: stream is not Ogg Opus")

// Read parses a single-stream Ogg Opus file, verifying page checksums.
func Read(r io.Reader) (*File, error) {
	br := bufio.NewReader(r)
	var packets [][]byte
	var partial []byte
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
		off := 0
		for _, l := range lacing {
			partial = append(partial, body[off:off+int(l)]...)
			off += int(l)
			if l < 255 {
				packets = append(packets, partial)
				partial = nil
			}
		}
	}
	if len(packets) < 2 || !bytes.HasPrefix(packets[0], []byte("OpusHead")) || len(packets[0]) < 19 {
		return nil, ErrNotOpus
	}
	if !bytes.HasPrefix(packets[1], []byte("OpusTags")) {
		return nil, errors.New("oggopus: missing OpusTags")
	}
	h := packets[0]
	return &File{
		Head:    Head{Channels: h[9], PreSkip: binary.LittleEndian.Uint16(h[10:]), InputSampleRate: binary.LittleEndian.Uint32(h[12:])},
		Packets: packets[2:],
	}, nil
}

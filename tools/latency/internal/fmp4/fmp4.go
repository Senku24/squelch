// Package fmp4 reads (and, for test origins, writes) the subset of fragmented MP4 (ISO/IEC
// 14496-12) used by the relay's audio parts: one audio track, an init segment with an `Opus`
// (or `mp4a`) sample entry, and media fragments of moof (mfhd, traf: tfhd, tfdt, trun) + mdat.
package fmp4

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// Init is what a player needs from the init segment.
type Init struct {
	TrackID    uint32
	Timescale  uint32
	Codec      string // sample entry fourcc: "Opus" or "mp4a"
	Channels   uint16
	SampleRate uint32 // from the sample entry (Opus: 48000) or dOps InputSampleRate
	PreSkip    uint16 // dOps, Opus only
	// trex defaults
	DefaultSampleDuration uint32
	DefaultSampleSize     uint32
}

// Sample is one coded audio frame.
type Sample struct {
	DTS      int64 // decode time in Init.Timescale ticks
	Duration uint32
	Data     []byte
}

type box struct {
	typ        string
	start, end int // whole box within the buffer
	body       int // payload start
}

// boxes splits b[from:to] into consecutive boxes.
func boxes(b []byte, from, to int) ([]box, error) {
	var out []box
	for p := from; p < to; {
		if to-p < 8 {
			return nil, fmt.Errorf("fmp4: truncated box header at %d", p)
		}
		size := int64(binary.BigEndian.Uint32(b[p:]))
		typ := string(b[p+4 : p+8])
		hdr := 8
		switch size {
		case 1:
			if to-p < 16 {
				return nil, fmt.Errorf("fmp4: truncated largesize %s at %d", typ, p)
			}
			size = int64(binary.BigEndian.Uint64(b[p+8:]))
			hdr = 16
		case 0:
			size = int64(to - p)
		}
		if size < int64(hdr) || size > int64(to-p) {
			return nil, fmt.Errorf("fmp4: box %q at %d has size %d, %d bytes left", typ, p, size, to-p)
		}
		out = append(out, box{typ: typ, start: p, end: p + int(size), body: p + hdr})
		p += int(size)
	}
	return out, nil
}

func children(b []byte, parent box) ([]box, error) { return boxes(b, parent.body, parent.end) }

func find(bs []box, typ string) (box, bool) {
	for _, x := range bs {
		if x.typ == typ {
			return x, true
		}
	}
	return box{}, false
}

// path descends through nested container boxes.
func path(b []byte, bs []box, types ...string) (box, error) {
	var cur box
	for i, t := range types {
		x, ok := find(bs, t)
		if !ok {
			return box{}, fmt.Errorf("fmp4: missing %s", joinPath(types[:i+1]))
		}
		cur = x
		if i < len(types)-1 {
			var err error
			if bs, err = children(b, cur); err != nil {
				return box{}, err
			}
		}
	}
	return cur, nil
}

func joinPath(t []string) string {
	s := ""
	for i, x := range t {
		if i > 0 {
			s += "/"
		}
		s += x
	}
	return s
}

type reader struct {
	b   []byte
	p   int
	err error
}

func (r *reader) need(n int) bool {
	if r.err == nil && r.p+n > len(r.b) {
		r.err = errors.New("fmp4: truncated box body")
	}
	return r.err == nil
}
func (r *reader) u8() uint8 {
	if !r.need(1) {
		return 0
	}
	r.p++
	return r.b[r.p-1]
}
func (r *reader) u16() uint16 {
	if !r.need(2) {
		return 0
	}
	r.p += 2
	return binary.BigEndian.Uint16(r.b[r.p-2:])
}
func (r *reader) u32() uint32 {
	if !r.need(4) {
		return 0
	}
	r.p += 4
	return binary.BigEndian.Uint32(r.b[r.p-4:])
}
func (r *reader) u64() uint64 {
	if !r.need(8) {
		return 0
	}
	r.p += 8
	return binary.BigEndian.Uint64(r.b[r.p-8:])
}
func (r *reader) skip(n int) {
	if r.need(n) {
		r.p += n
	}
}

// fullBox reads version and flags.
func (r *reader) fullBox() (uint8, uint32) {
	v := r.u32()
	return uint8(v >> 24), v & 0xffffff
}

func bodyReader(b []byte, x box) *reader { return &reader{b: b[:x.end], p: x.body} }

// ParseInit parses an init segment (ftyp + moov) with exactly one audio track.
func ParseInit(b []byte) (*Init, error) {
	top, err := boxes(b, 0, len(b))
	if err != nil {
		return nil, err
	}
	moov, err := path(b, top, "moov")
	if err != nil {
		return nil, err
	}
	mbs, err := children(b, moov)
	if err != nil {
		return nil, err
	}
	in := &Init{}
	trak, err := path(b, mbs, "trak")
	if err != nil {
		return nil, err
	}
	tbs, err := children(b, trak)
	if err != nil {
		return nil, err
	}
	tkhd, err := path(b, tbs, "tkhd")
	if err != nil {
		return nil, err
	}
	r := bodyReader(b, tkhd)
	if v, _ := r.fullBox(); v == 1 {
		r.skip(16)
	} else {
		r.skip(8)
	}
	in.TrackID = r.u32()

	mdhd, err := path(b, tbs, "mdia", "mdhd")
	if err != nil {
		return nil, err
	}
	r = bodyReader(b, mdhd)
	if v, _ := r.fullBox(); v == 1 {
		r.skip(16)
	} else {
		r.skip(8)
	}
	in.Timescale = r.u32()
	if r.err != nil {
		return nil, r.err
	}
	if in.Timescale == 0 {
		return nil, errors.New("fmp4: mdhd timescale is 0")
	}

	stsd, err := path(b, tbs, "mdia", "minf", "stbl", "stsd")
	if err != nil {
		return nil, err
	}
	// stsd: fullbox + entry_count, then sample entries.
	entries, err := boxes(b, stsd.body+8, stsd.end)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, errors.New("fmp4: stsd has no sample entry")
	}
	se := entries[0]
	in.Codec = se.typ
	// AudioSampleEntry: 6 reserved, 2 data_reference_index, 8 reserved, channelcount, samplesize,
	// 4 reserved, samplerate 16.16; then child boxes.
	r = bodyReader(b, se)
	r.skip(16)
	in.Channels = r.u16()
	r.skip(6)
	in.SampleRate = r.u32() >> 16
	if r.err != nil {
		return nil, r.err
	}
	if se.typ == "Opus" {
		sub, err := boxes(b, se.body+28, se.end)
		if err != nil {
			return nil, err
		}
		dops, ok := find(sub, "dOps")
		if !ok {
			return nil, errors.New("fmp4: Opus sample entry without dOps")
		}
		r = bodyReader(b, dops)
		r.skip(2) // version, OutputChannelCount
		in.PreSkip = r.u16()
		if sr := r.u32(); sr != 0 {
			in.SampleRate = sr
		}
		if r.err != nil {
			return nil, r.err
		}
	}

	if mvex, ok := find(mbs, "mvex"); ok {
		xbs, err := children(b, mvex)
		if err != nil {
			return nil, err
		}
		for _, x := range xbs {
			if x.typ != "trex" {
				continue
			}
			r = bodyReader(b, x)
			r.fullBox()
			if r.u32() != in.TrackID {
				continue
			}
			r.skip(4) // default_sample_description_index
			in.DefaultSampleDuration = r.u32()
			in.DefaultSampleSize = r.u32()
			if r.err != nil {
				return nil, r.err
			}
		}
	}
	return in, nil
}

// tfhd flags.
const (
	tfhdBaseDataOffset    = 0x000001
	tfhdSampleDescIndex   = 0x000002
	tfhdDefaultDuration   = 0x000008
	tfhdDefaultSize       = 0x000010
	tfhdDefaultFlags      = 0x000020
	tfhdDefaultBaseIsMoof = 0x020000
)

// trun flags.
const (
	trunDataOffset       = 0x000001
	trunFirstSampleFlags = 0x000004
	trunDuration         = 0x000100
	trunSize             = 0x000200
	trunFlags            = 0x000400
	trunCTO              = 0x000800
)

// ParseFragments returns every sample of in.TrackID in b, which holds one or more moof+mdat pairs
// (a part, or a whole segment). Other top-level boxes (styp, sidx, prft, emsg) are ignored.
func ParseFragments(in *Init, b []byte) ([]Sample, error) {
	top, err := boxes(b, 0, len(b))
	if err != nil {
		return nil, err
	}
	var out []Sample
	for i, moof := range top {
		if moof.typ != "moof" {
			continue
		}
		// The mdat following this moof bounds the sample data.
		var mdat *box
		for j := i + 1; j < len(top) && top[j].typ != "moof"; j++ {
			if top[j].typ == "mdat" {
				mdat = &top[j]
				break
			}
		}
		if mdat == nil {
			return nil, fmt.Errorf("fmp4: moof at %d without mdat", moof.start)
		}
		mbs, err := children(b, moof)
		if err != nil {
			return nil, err
		}
		for _, traf := range mbs {
			if traf.typ != "traf" {
				continue
			}
			s, err := parseTraf(in, b, moof, *mdat, traf)
			if err != nil {
				return nil, err
			}
			out = append(out, s...)
		}
	}
	return out, nil
}

func parseTraf(in *Init, b []byte, moof, mdat, traf box) ([]Sample, error) {
	tbs, err := children(b, traf)
	if err != nil {
		return nil, err
	}
	tfhd, err := path(b, tbs, "tfhd")
	if err != nil {
		return nil, err
	}
	r := bodyReader(b, tfhd)
	_, flags := r.fullBox()
	if r.u32() != in.TrackID {
		return nil, nil
	}
	base := int64(moof.start) // default-base-is-moof, or the first traf without base_data_offset
	if flags&tfhdBaseDataOffset != 0 {
		base = int64(r.u64())
	}
	if flags&tfhdSampleDescIndex != 0 {
		r.skip(4)
	}
	defDur, defSize := in.DefaultSampleDuration, in.DefaultSampleSize
	if flags&tfhdDefaultDuration != 0 {
		defDur = r.u32()
	}
	if flags&tfhdDefaultSize != 0 {
		defSize = r.u32()
	}
	if r.err != nil {
		return nil, r.err
	}

	tfdt, err := path(b, tbs, "tfdt")
	if err != nil {
		return nil, err
	}
	r = bodyReader(b, tfdt)
	var dts int64
	if v, _ := r.fullBox(); v == 1 {
		dts = int64(r.u64())
	} else {
		dts = int64(r.u32())
	}
	if r.err != nil {
		return nil, r.err
	}

	var out []Sample
	next := int64(mdat.body) // trun without data_offset: data follows the previous run
	for _, tr := range tbs {
		if tr.typ != "trun" {
			continue
		}
		r = bodyReader(b, tr)
		_, tf := r.fullBox()
		n := r.u32()
		off := next
		if tf&trunDataOffset != 0 {
			off = base + int64(int32(r.u32()))
		}
		if tf&trunFirstSampleFlags != 0 {
			r.skip(4)
		}
		if r.err != nil {
			return nil, r.err
		}
		for range n {
			d, sz := defDur, defSize
			if tf&trunDuration != 0 {
				d = r.u32()
			}
			if tf&trunSize != 0 {
				sz = r.u32()
			}
			if tf&trunFlags != 0 {
				r.skip(4)
			}
			if tf&trunCTO != 0 {
				r.skip(4)
			}
			if r.err != nil {
				return nil, r.err
			}
			if off < int64(mdat.body) || off+int64(sz) > int64(mdat.end) {
				return nil, fmt.Errorf("fmp4: sample data [%d,+%d) outside mdat [%d,%d)", off, sz, mdat.body, mdat.end)
			}
			out = append(out, Sample{DTS: dts, Duration: d, Data: b[off : off+int64(sz)]})
			dts += int64(d)
			off += int64(sz)
		}
		next = off
	}
	return out, nil
}

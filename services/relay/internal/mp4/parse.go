package mp4

import (
	"encoding/binary"
	"fmt"
)

// Box is a parsed box. Payload excludes the 8-byte header; Children is set for containers.
type Box struct {
	Type     string
	Payload  []byte
	Children []Box
}

// childOffset is where children start inside the payload of a container box.
var childOffset = map[string]int{
	"moov": 0, "trak": 0, "mdia": 0, "minf": 0, "dinf": 0, "stbl": 0, "mvex": 0, "moof": 0, "traf": 0,
	"stsd": 8, "dref": 8, // full box + entry_count
	"Opus": 28, "mp4a": 28, // audio sample entry
	"esds": -1, // leaf (descriptors)
}

// Parse parses a sequence of boxes (used by tests and diagnostics).
func Parse(b []byte) ([]Box, error) {
	var out []Box
	for len(b) > 0 {
		if len(b) < 8 {
			return nil, fmt.Errorf("mp4: %d trailing bytes", len(b))
		}
		size := int(binary.BigEndian.Uint32(b))
		if size < 8 || size > len(b) {
			return nil, fmt.Errorf("mp4: box %q size %d out of range (%d left)", b[4:8], size, len(b))
		}
		box := Box{Type: string(b[4:8]), Payload: b[8:size]}
		if off, ok := childOffset[box.Type]; ok && off >= 0 {
			if off > len(box.Payload) {
				return nil, fmt.Errorf("mp4: %s too short", box.Type)
			}
			kids, err := Parse(box.Payload[off:])
			if err != nil {
				return nil, fmt.Errorf("%s: %w", box.Type, err)
			}
			box.Children = kids
		}
		out = append(out, box)
		b = b[size:]
	}
	return out, nil
}

// Find returns the first box at the given path (e.g. "moov", "trak", "mdia").
func Find(boxes []Box, path ...string) (Box, bool) {
	for _, b := range boxes {
		if b.Type != path[0] {
			continue
		}
		if len(path) == 1 {
			return b, true
		}
		if r, ok := Find(b.Children, path[1:]...); ok {
			return r, true
		}
	}
	return Box{}, false
}

// FragmentInfo summarises one moof + mdat pair.
type FragmentInfo struct {
	Seq       uint32
	BaseTime  uint64
	SampleDur uint32
	Sizes     []uint32
	Samples   [][]byte
}

// ParseFragments parses a media segment made of moof + mdat pairs and checks the data offsets.
func ParseFragments(b []byte) ([]FragmentInfo, error) {
	var out []FragmentInfo
	for len(b) > 0 {
		boxes, err := Parse(b[:boxEnd(b, 2)])
		if err != nil {
			return nil, err
		}
		if len(boxes) != 2 || boxes[0].Type != "moof" || boxes[1].Type != "mdat" {
			return nil, fmt.Errorf("mp4: want moof+mdat")
		}
		moofSize := len(boxes[0].Payload) + 8
		var fi FragmentInfo
		mfhd, _ := Find(boxes, "moof", "mfhd")
		tfhd, _ := Find(boxes, "moof", "traf", "tfhd")
		tfdt, _ := Find(boxes, "moof", "traf", "tfdt")
		trun, ok := Find(boxes, "moof", "traf", "trun")
		if !ok || len(mfhd.Payload) < 8 || len(tfhd.Payload) < 12 || len(tfdt.Payload) < 12 || len(trun.Payload) < 12 {
			return nil, fmt.Errorf("mp4: incomplete moof")
		}
		fi.Seq = binary.BigEndian.Uint32(mfhd.Payload[4:])
		if flags := binary.BigEndian.Uint32(tfhd.Payload) & 0xFFFFFF; flags&tfhdDefaultBaseIsMoof == 0 || flags&tfhdDefaultDuration == 0 {
			return nil, fmt.Errorf("mp4: tfhd flags %#x", flags)
		}
		fi.SampleDur = binary.BigEndian.Uint32(tfhd.Payload[8:])
		if tfdt.Payload[0] != 1 {
			return nil, fmt.Errorf("mp4: tfdt version %d", tfdt.Payload[0])
		}
		fi.BaseTime = binary.BigEndian.Uint64(tfdt.Payload[4:])
		n := int(binary.BigEndian.Uint32(trun.Payload[4:]))
		off := int(binary.BigEndian.Uint32(trun.Payload[8:]))
		if len(trun.Payload) < 12+4*n {
			return nil, fmt.Errorf("mp4: trun truncated")
		}
		if off != moofSize+8 {
			return nil, fmt.Errorf("mp4: data_offset %d, want %d", off, moofSize+8)
		}
		data := boxes[1].Payload
		for i := range n {
			sz := binary.BigEndian.Uint32(trun.Payload[12+4*i:])
			if int(sz) > len(data) {
				return nil, fmt.Errorf("mp4: sample %d overruns mdat", i)
			}
			fi.Sizes = append(fi.Sizes, sz)
			fi.Samples = append(fi.Samples, data[:sz])
			data = data[sz:]
		}
		if len(data) != 0 {
			return nil, fmt.Errorf("mp4: %d unused mdat bytes", len(data))
		}
		out = append(out, fi)
		b = b[boxEnd(b, 2):]
	}
	return out, nil
}

// boxEnd returns the byte length of the first n boxes in b (or len(b) if malformed; Parse reports it).
func boxEnd(b []byte, n int) int {
	off := 0
	for range n {
		if len(b)-off < 8 {
			return len(b)
		}
		sz := int(binary.BigEndian.Uint32(b[off:]))
		if sz < 8 || off+sz > len(b) {
			return len(b)
		}
		off += sz
	}
	return off
}

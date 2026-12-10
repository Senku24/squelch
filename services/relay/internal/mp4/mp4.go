// Package mp4 is a minimal fragmented-MP4 (ISOBMFF, CMAF-style) muxer for one audio track:
// an init segment (ftyp + moov) and media fragments (moof + mdat). It supports exactly what the
// relay needs: Opus (`Opus` + `dOps`) and AAC-LC (`mp4a` + `esds`), one sample description,
// fixed-duration samples, every sample a sync sample.
package mp4

import (
	"encoding/binary"
	"fmt"
)

// Codec of the single track.
type Codec int

const (
	Opus Codec = iota
	AAC
)

// TrackID is the only track's id.
const TrackID = 1

// Track describes the audio track.
type Track struct {
	Codec      Codec
	Timescale  uint32 // media timescale (Opus: 48000; AAC: sample rate)
	SampleRate uint32 // AudioSampleEntry samplerate (Opus: 48000; AAC: sample rate)
	Channels   uint16

	// Opus (dOps).
	InputSampleRate uint32 // original input rate, informational
	PreSkip         uint16 // in 48 kHz samples

	// AAC (esds).
	AudioSpecificConfig []byte
	MaxBitrate          uint32
	AvgBitrate          uint32
}

type writer struct{ b []byte }

func (w *writer) u8(v uint8)   { w.b = append(w.b, v) }
func (w *writer) u16(v uint16) { w.b = binary.BigEndian.AppendUint16(w.b, v) }
func (w *writer) u32(v uint32) { w.b = binary.BigEndian.AppendUint32(w.b, v) }
func (w *writer) u64(v uint64) { w.b = binary.BigEndian.AppendUint64(w.b, v) }
func (w *writer) zeros(n int)  { w.b = append(w.b, make([]byte, n)...) }
func (w *writer) str(s string) { w.b = append(w.b, s...) }

func (w *writer) box(typ string, body func()) {
	start := len(w.b)
	w.u32(0)
	w.str(typ)
	body()
	binary.BigEndian.PutUint32(w.b[start:], uint32(len(w.b)-start))
}

func (w *writer) fullBox(typ string, version uint8, flags uint32, body func()) {
	w.box(typ, func() {
		w.u32(uint32(version)<<24 | flags&0xFFFFFF)
		body()
	})
}

var unityMatrix = [9]uint32{0x00010000, 0, 0, 0, 0x00010000, 0, 0, 0, 0x40000000}

func (w *writer) matrix() {
	for _, v := range unityMatrix {
		w.u32(v)
	}
}

// Init returns the init segment (ftyp + moov) for t.
func Init(t Track) ([]byte, error) {
	if t.Timescale == 0 || t.SampleRate == 0 || t.SampleRate > 0xFFFF {
		return nil, fmt.Errorf("mp4: bad timescale %d / sample rate %d", t.Timescale, t.SampleRate)
	}
	if t.Channels == 0 {
		t.Channels = 1
	}
	if t.Codec == AAC && len(t.AudioSpecificConfig) == 0 {
		return nil, fmt.Errorf("mp4: AAC track needs an AudioSpecificConfig")
	}
	w := &writer{}
	w.box("ftyp", func() {
		w.str("iso6")
		w.u32(0)
		for _, b := range []string{"iso6", "cmfc", "mp41"} {
			w.str(b)
		}
	})
	w.box("moov", func() {
		w.fullBox("mvhd", 0, 0, func() {
			w.u32(0) // creation_time
			w.u32(0) // modification_time
			w.u32(t.Timescale)
			w.u32(0)          // duration (fragmented)
			w.u32(0x00010000) // rate 1.0
			w.u16(0x0100)     // volume 1.0
			w.zeros(10)
			w.matrix()
			w.zeros(24) // pre_defined
			w.u32(TrackID + 1)
		})
		w.box("trak", func() {
			w.fullBox("tkhd", 0, 0x3, func() { // enabled | in_movie
				w.u32(0)
				w.u32(0)
				w.u32(TrackID)
				w.u32(0) // reserved
				w.u32(0) // duration
				w.zeros(8)
				w.u16(0)      // layer
				w.u16(1)      // alternate_group
				w.u16(0x0100) // volume
				w.u16(0)
				w.matrix()
				w.u32(0) // width
				w.u32(0) // height
			})
			w.box("mdia", func() {
				w.fullBox("mdhd", 0, 0, func() {
					w.u32(0)
					w.u32(0)
					w.u32(t.Timescale)
					w.u32(0)
					w.u16(0x55C4) // "und"
					w.u16(0)
				})
				w.fullBox("hdlr", 0, 0, func() {
					w.u32(0)
					w.str("soun")
					w.zeros(12)
					w.str("SoundHandler\x00")
				})
				w.box("minf", func() {
					w.fullBox("smhd", 0, 0, func() { w.u16(0); w.u16(0) })
					w.box("dinf", func() {
						w.fullBox("dref", 0, 0, func() {
							w.u32(1)
							w.fullBox("url ", 0, 1, func() {}) // self-contained
						})
					})
					w.box("stbl", func() {
						w.fullBox("stsd", 0, 0, func() {
							w.u32(1)
							w.sampleEntry(t)
						})
						w.fullBox("stts", 0, 0, func() { w.u32(0) })
						w.fullBox("stsc", 0, 0, func() { w.u32(0) })
						w.fullBox("stsz", 0, 0, func() { w.u32(0); w.u32(0) })
						w.fullBox("stco", 0, 0, func() { w.u32(0) })
					})
				})
			})
		})
		w.box("mvex", func() {
			w.fullBox("trex", 0, 0, func() {
				w.u32(TrackID)
				w.u32(1) // default_sample_description_index
				w.u32(0)
				w.u32(0)
				w.u32(0)
			})
		})
	})
	return w.b, nil
}

func (w *writer) sampleEntry(t Track) {
	typ := "Opus"
	if t.Codec == AAC {
		typ = "mp4a"
	}
	w.box(typ, func() {
		w.zeros(6) // reserved
		w.u16(1)   // data_reference_index
		w.zeros(8) // reserved
		w.u16(t.Channels)
		w.u16(16) // samplesize
		w.u16(0)  // pre_defined
		w.u16(0)  // reserved
		w.u32(t.SampleRate << 16)
		switch t.Codec {
		case Opus:
			w.box("dOps", func() {
				w.u8(0) // Version
				w.u8(uint8(t.Channels))
				w.u16(t.PreSkip)
				w.u32(t.InputSampleRate)
				w.u16(0) // OutputGain
				w.u8(0)  // ChannelMappingFamily
			})
		case AAC:
			w.fullBox("esds", 0, 0, func() { w.esDescriptor(t) })
		}
	})
}

// descriptor writes an MPEG-4 descriptor with a 1-byte length (all of ours are < 128 bytes).
func (w *writer) descriptor(tag uint8, body func()) {
	w.u8(tag)
	at := len(w.b)
	w.u8(0)
	body()
	w.b[at] = uint8(len(w.b) - at - 1)
}

func (w *writer) esDescriptor(t Track) {
	w.descriptor(0x03, func() { // ES_Descriptor
		w.u16(TrackID)
		w.u8(0)                     // flags
		w.descriptor(0x04, func() { // DecoderConfigDescriptor
			w.u8(0x40)           // objectTypeIndication: MPEG-4 Audio
			w.u8(0x05<<2 | 0x01) // streamType audio, upStream 0, reserved 1
			w.u8(0)              // bufferSizeDB (24 bits)
			w.u16(0)
			w.u32(t.MaxBitrate)
			w.u32(t.AvgBitrate)
			w.descriptor(0x05, func() { w.b = append(w.b, t.AudioSpecificConfig...) })
		})
		w.descriptor(0x06, func() { w.u8(0x02) }) // SLConfigDescriptor: MP4
	})
}

const (
	tfhdDefaultBaseIsMoof = 0x020000
	tfhdDefaultDuration   = 0x000008
	tfhdDefaultFlags      = 0x000020
	trunDataOffset        = 0x000001
	trunSampleSize        = 0x000200
	syncSampleFlags       = 0x02000000 // sample_depends_on = 2 (independent)
)

// Fragment returns one media fragment (moof + mdat) holding samples, each sampleDur ticks long,
// starting at baseTime ticks.
func Fragment(seq uint32, baseTime uint64, sampleDur uint32, samples [][]byte) []byte {
	w := &writer{}
	var dataOffsetAt int
	w.box("moof", func() {
		w.fullBox("mfhd", 0, 0, func() { w.u32(seq) })
		w.box("traf", func() {
			w.fullBox("tfhd", 0, tfhdDefaultBaseIsMoof|tfhdDefaultDuration|tfhdDefaultFlags, func() {
				w.u32(TrackID)
				w.u32(sampleDur)
				w.u32(syncSampleFlags)
			})
			w.fullBox("tfdt", 1, 0, func() { w.u64(baseTime) })
			w.fullBox("trun", 0, trunDataOffset|trunSampleSize, func() {
				w.u32(uint32(len(samples)))
				dataOffsetAt = len(w.b)
				w.u32(0)
				for _, s := range samples {
					w.u32(uint32(len(s)))
				}
			})
		})
	})
	binary.BigEndian.PutUint32(w.b[dataOffsetAt:], uint32(len(w.b)+8))
	w.box("mdat", func() {
		for _, s := range samples {
			w.b = append(w.b, s...)
		}
	})
	return w.b
}

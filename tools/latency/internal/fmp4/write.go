package fmp4

import "encoding/binary"

// Writer side, for test origins: an Opus init segment and moof+mdat fragments shaped like the
// relay's output (contracts/relay.md §3: timescale 48000, `Opus` + `dOps`, default-base-is-moof).

func mk(typ string, payload ...[]byte) []byte {
	n := 8
	for _, p := range payload {
		n += len(p)
	}
	b := make([]byte, 8, n)
	binary.BigEndian.PutUint32(b, uint32(n))
	copy(b[4:], typ)
	for _, p := range payload {
		b = append(b, p...)
	}
	return b
}

func full(version uint8, flags uint32, rest ...any) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(version)<<24|flags)
	return appendAll(b, rest...)
}

func appendAll(b []byte, vals ...any) []byte {
	for _, v := range vals {
		switch x := v.(type) {
		case uint8:
			b = append(b, x)
		case uint16:
			b = binary.BigEndian.AppendUint16(b, x)
		case uint32:
			b = binary.BigEndian.AppendUint32(b, x)
		case uint64:
			b = binary.BigEndian.AppendUint64(b, x)
		case []byte:
			b = append(b, x...)
		default:
			panic("fmp4: unsupported field type")
		}
	}
	return b
}

var unityMatrix = appendAll(nil, uint32(0x10000), uint32(0), uint32(0), uint32(0), uint32(0x10000), uint32(0), uint32(0), uint32(0), uint32(0x40000000))

// OpusInit builds an init segment for one mono Opus track (track 1) at timescale 48000.
func OpusInit(inputSampleRate uint32, preSkip uint16) []byte {
	const ts = 48000
	dops := mk("dOps", appendAll(nil, uint8(0), uint8(1), preSkip, inputSampleRate, uint16(0), uint8(0)))
	entry := mk("Opus", appendAll(nil, make([]byte, 6), uint16(1), make([]byte, 8), uint16(1), uint16(16), uint32(0), uint32(ts<<16)), dops)
	stbl := mk("stbl",
		mk("stsd", full(0, 0, uint32(1)), entry),
		mk("stts", full(0, 0, uint32(0))),
		mk("stsc", full(0, 0, uint32(0))),
		mk("stsz", full(0, 0, uint32(0), uint32(0))),
		mk("stco", full(0, 0, uint32(0))))
	minf := mk("minf",
		mk("smhd", full(0, 0, uint32(0))),
		mk("dinf", mk("dref", full(0, 0, uint32(1)), mk("url ", full(0, 1)))),
		stbl)
	mdia := mk("mdia",
		mk("mdhd", full(0, 0, uint32(0), uint32(0), uint32(ts), uint32(0), uint16(0x55c4), uint16(0))),
		mk("hdlr", full(0, 0, uint32(0), []byte("soun"), make([]byte, 12), []byte("audio\x00"))),
		minf)
	trak := mk("trak",
		mk("tkhd", full(0, 3, uint32(0), uint32(0), uint32(1), uint32(0), uint32(0), make([]byte, 8), uint16(0), uint16(0), uint16(0x0100), uint16(0), unityMatrix, uint32(0), uint32(0))),
		mdia)
	moov := mk("moov",
		mk("mvhd", full(0, 0, uint32(0), uint32(0), uint32(ts), uint32(0), uint32(0x10000), uint16(0x0100), make([]byte, 10), unityMatrix, make([]byte, 24), uint32(2))),
		trak,
		mk("mvex", mk("trex", full(0, 0, uint32(1), uint32(1), uint32(960), uint32(0), uint32(0)))))
	return append(mk("ftyp", []byte("iso6"), uint32Bytes(0), []byte("iso6cmfcdash")), moov...)
}

func uint32Bytes(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }

// Fragment builds one moof+mdat for track 1 with samples starting at baseDTS (timescale ticks),
// each lasting dur ticks.
func Fragment(seq uint32, baseDTS uint64, dur uint32, packets [][]byte) []byte {
	trunBody := full(0, trunDataOffset|trunDuration|trunSize, uint32(len(packets)), uint32(0))
	offPos := len(trunBody) - 4
	var data []byte
	for _, p := range packets {
		trunBody = appendAll(trunBody, dur, uint32(len(p)))
		data = append(data, p...)
	}
	build := func() []byte {
		return mk("moof",
			mk("mfhd", full(0, 0, seq)),
			mk("traf",
				mk("tfhd", full(0, tfhdDefaultBaseIsMoof, uint32(1))),
				mk("tfdt", full(1, 0, baseDTS)),
				mk("trun", trunBody)))
	}
	moof := build()
	binary.BigEndian.PutUint32(trunBody[offPos:], uint32(len(moof)+8))
	moof = build()
	return append(moof, mk("mdat", data)...)
}

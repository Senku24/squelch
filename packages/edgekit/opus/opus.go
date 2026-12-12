//go:build cgo

// Package opus is a minimal libopus binding for the Squelch audio profile: 16 kHz mono,
// 20 ms frames, 24 kbps VBR, VoIP application (contracts/edge-protocol.md "audio"). The edge
// encodes; ingest and the relay decode (VAD, AAC fallback). Importing it needs cgo; packages
// that do not import it (the simulator) stay pure Go.
//
// It needs libopus headers and library: Debian/Raspberry Pi OS `libopus-dev`, Alpine
// `opus-dev`, macOS `brew install opus`.
package opus

/*
#cgo linux LDFLAGS: -lopus
#cgo darwin CFLAGS: -I/opt/homebrew/include -I/usr/local/include
#cgo darwin LDFLAGS: -L/opt/homebrew/lib -L/usr/local/lib -lopus
#include <opus/opus.h>

// opus_encoder_ctl is variadic; cgo cannot call it directly.
static int sq_configure(OpusEncoder *e, int bitrate) {
	int err;
	if ((err = opus_encoder_ctl(e, OPUS_SET_BITRATE(bitrate))) != OPUS_OK) return err;
	if ((err = opus_encoder_ctl(e, OPUS_SET_VBR(1))) != OPUS_OK) return err;
	if ((err = opus_encoder_ctl(e, OPUS_SET_SIGNAL(OPUS_SIGNAL_VOICE))) != OPUS_OK) return err;
	if ((err = opus_encoder_ctl(e, OPUS_SET_BANDWIDTH(OPUS_BANDWIDTH_WIDEBAND))) != OPUS_OK) return err;
	if ((err = opus_encoder_ctl(e, OPUS_SET_COMPLEXITY(8))) != OPUS_OK) return err;
	return OPUS_OK;
}
static int sq_reset(OpusEncoder *e) { return opus_encoder_ctl(e, OPUS_RESET_STATE); }
static int sq_lookahead(OpusEncoder *e) { opus_int32 v = 0; opus_encoder_ctl(e, OPUS_GET_LOOKAHEAD(&v)); return v; }
*/
import "C"

import (
	"errors"
	"fmt"
	"unsafe"
)

const (
	SampleRate   = 16000
	FrameSamples = 320 // 20 ms
	Bitrate      = 24000
	maxPacket    = 1500
)

// Encoder encodes 20 ms frames of 16 kHz mono PCM. Not safe for concurrent use.
type Encoder struct {
	e   *C.OpusEncoder
	out [maxPacket]byte
}

// NewEncoder creates an encoder with the edge profile.
func NewEncoder() (*Encoder, error) {
	var cerr C.int
	e := C.opus_encoder_create(SampleRate, 1, C.OPUS_APPLICATION_VOIP, &cerr)
	if cerr != C.OPUS_OK || e == nil {
		return nil, fmt.Errorf("opus: create: %s", C.GoString(C.opus_strerror(cerr)))
	}
	if r := C.sq_configure(e, Bitrate); r != C.OPUS_OK {
		C.opus_encoder_destroy(e)
		return nil, fmt.Errorf("opus: configure: %s", C.GoString(C.opus_strerror(r)))
	}
	return &Encoder{e: e}, nil
}

// Encode encodes exactly FrameSamples samples and returns a new packet slice.
func (enc *Encoder) Encode(pcm []int16) ([]byte, error) {
	if enc.e == nil {
		return nil, errors.New("opus: encoder closed")
	}
	if len(pcm) != FrameSamples {
		return nil, fmt.Errorf("opus: frame has %d samples, want %d", len(pcm), FrameSamples)
	}
	n := C.opus_encode(enc.e, (*C.opus_int16)(unsafe.Pointer(&pcm[0])), FrameSamples,
		(*C.uchar)(unsafe.Pointer(&enc.out[0])), maxPacket)
	if n < 0 {
		return nil, fmt.Errorf("opus: encode: %s", C.GoString(C.opus_strerror(n)))
	}
	return append([]byte(nil), enc.out[:n]...), nil
}

// Reset clears the encoder state (start of a new transmission).
func (enc *Encoder) Reset() error {
	if r := C.sq_reset(enc.e); r != C.OPUS_OK {
		return fmt.Errorf("opus: reset: %s", C.GoString(C.opus_strerror(r)))
	}
	return nil
}

// Lookahead is the encoder delay in samples at 16 kHz.
func (enc *Encoder) Lookahead() int { return int(C.sq_lookahead(enc.e)) }

// Close frees the encoder.
func (enc *Encoder) Close() {
	if enc.e != nil {
		C.opus_encoder_destroy(enc.e)
		enc.e = nil
	}
}

// Decoder decodes 20 ms packets to 16 kHz mono PCM. Not safe for concurrent use.
type Decoder struct {
	d   *C.OpusDecoder
	pcm [FrameSamples * 6]int16 // up to 120 ms
}

// NewDecoder creates a 16 kHz mono decoder.
func NewDecoder() (*Decoder, error) {
	var cerr C.int
	d := C.opus_decoder_create(SampleRate, 1, &cerr)
	if cerr != C.OPUS_OK || d == nil {
		return nil, fmt.Errorf("opus: create decoder: %s", C.GoString(C.opus_strerror(cerr)))
	}
	return &Decoder{d: d}, nil
}

// Decode decodes one packet and returns a new PCM slice (320 samples for a 20 ms packet). A nil
// packet runs packet-loss concealment for one 20 ms frame.
func (dec *Decoder) Decode(packet []byte) ([]int16, error) {
	if dec.d == nil {
		return nil, errors.New("opus: decoder closed")
	}
	var data *C.uchar
	if len(packet) > 0 {
		data = (*C.uchar)(unsafe.Pointer(&packet[0]))
	}
	frame := C.int(len(dec.pcm))
	if len(packet) == 0 {
		frame = FrameSamples
	}
	n := C.opus_decode(dec.d, data, C.opus_int32(len(packet)), (*C.opus_int16)(unsafe.Pointer(&dec.pcm[0])), frame, 0)
	if n < 0 {
		return nil, fmt.Errorf("opus: decode: %s", C.GoString(C.opus_strerror(n)))
	}
	return append([]int16(nil), dec.pcm[:n]...), nil
}

// Close frees the decoder.
func (dec *Decoder) Close() {
	if dec.d != nil {
		C.opus_decoder_destroy(dec.d)
		dec.d = nil
	}
}

// Version is the libopus version string.
func Version() string { return C.GoString(C.opus_get_version_string()) }

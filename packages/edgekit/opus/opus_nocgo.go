//go:build !cgo

package opus

import "errors"

const (
	SampleRate   = 16000
	FrameSamples = 320
	Bitrate      = 24000
)

// Encoder is unavailable without cgo: importers link libopus.
type Encoder struct{}

var errNoCgo = errors.New("opus: built without cgo; rebuild with CGO_ENABLED=1 and libopus")

func NewEncoder() (*Encoder, error)             { return nil, errNoCgo }
func (*Encoder) Encode([]int16) ([]byte, error) { return nil, errNoCgo }
func (*Encoder) Reset() error                   { return errNoCgo }
func (*Encoder) Lookahead() int                 { return 0 }
func (*Encoder) Close()                         {}
func Version() string                           { return "unavailable (no cgo)" }

// Decoder is unavailable without cgo.
type Decoder struct{}

func NewDecoder() (*Decoder, error)             { return nil, errNoCgo }
func (*Decoder) Decode([]byte) ([]int16, error) { return nil, errNoCgo }
func (*Decoder) Close()                         {}

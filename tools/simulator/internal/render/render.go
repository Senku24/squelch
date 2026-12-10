// Package render turns scenario transmissions into radio-sounding audio: TTS speech (or a test
// tone, or carrier noise) -> 16 kHz mono PCM with an airband filter and hiss -> 20 ms Opus packets.
//
// Speech comes only from local TTS engines (macOS `say`, `espeak-ng`) or the built-in synthetic
// voice; no recorded or third-party audio is used. Results are cached by content hash.
package render

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/squelch/squelch/packages/edgekit/oggopus"
)

// Version changes whenever the processing chain changes, invalidating the cache.
const Version = "radio-v1"

// SampleRate of all PCM produced here.
const SampleRate = 16000

// Audio is one rendered clip.
type Audio struct {
	PCM     []int16  // 16 kHz mono, with radio filter and hiss (raw mode)
	Packets [][]byte // 20 ms Opus packets, 16 kHz mono, 24 kbps VBR (edge mode)
}

// Duration of the clip in milliseconds, by Opus packet count.
func (a Audio) DurationMs() int64 { return int64(len(a.Packets)) * 20 }

// Engine synthesises speech to a WAV file.
type Engine interface {
	Name() string
	Speak(ctx context.Context, text, voice, outWAV string) error
}

// Renderer renders and caches audio.
type Renderer struct {
	Engine   Engine
	CacheDir string
	FFmpeg   string
	mu       sync.Mutex
	inflight map[string]*sync.WaitGroup
}

// New picks an engine ("auto", "say", "espeak-ng" or "synth") and checks ffmpeg is present.
func New(engine, cacheDir string) (*Renderer, error) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, errors.New("ffmpeg with libopus is required to render audio (brew install ffmpeg / apt-get install ffmpeg)")
	}
	e, err := pickEngine(engine)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return nil, err
	}
	return &Renderer{Engine: e, CacheDir: cacheDir, FFmpeg: ff, inflight: map[string]*sync.WaitGroup{}}, nil
}

func pickEngine(name string) (Engine, error) {
	switch name {
	case "say":
		if _, err := exec.LookPath("say"); err != nil {
			return nil, errors.New("tts engine say not found (macOS only)")
		}
		return sayEngine{}, nil
	case "espeak-ng":
		if _, err := exec.LookPath("espeak-ng"); err != nil {
			return nil, errors.New("tts engine espeak-ng not found")
		}
		return espeakEngine{}, nil
	case "synth":
		return synthEngine{}, nil
	case "", "auto":
		for _, n := range []string{"say", "espeak-ng"} {
			if e, err := pickEngine(n); err == nil {
				return e, nil
			}
		}
		return synthEngine{}, nil
	}
	return nil, fmt.Errorf("unknown tts engine %q", name)
}

// Speech renders a spoken transmission.
func (r *Renderer) Speech(ctx context.Context, text, voice string) (Audio, error) {
	key := r.key("speech", r.Engine.Name(), voice, text)
	return r.cached(key, func(dir string) ([]int16, error) {
		wav := filepath.Join(dir, "tts.wav")
		if err := r.Engine.Speak(ctx, text, voice, wav); err != nil {
			return nil, fmt.Errorf("tts %s: %w", r.Engine.Name(), err)
		}
		return r.radio(ctx, wav, seedOf(key))
	})
}

// Tone renders a test tone keyed like a transmission (latency harness beeps).
func (r *Renderer) Tone(ctx context.Context, hz, seconds float64) (Audio, error) {
	key := r.key("tone", fmt.Sprint(hz), fmt.Sprint(seconds))
	return r.cached(key, func(dir string) ([]int16, error) {
		n := int(seconds * SampleRate)
		pcm := make([]int16, n)
		for i := range pcm {
			pcm[i] = int16(0.5 * math.MaxInt16 * math.Sin(2*math.Pi*hz*float64(i)/SampleRate))
		}
		wav := filepath.Join(dir, "tone.wav")
		if err := writeWAV(wav, pcm); err != nil {
			return nil, err
		}
		return r.radio(ctx, wav, seedOf(key))
	})
}

// Beep renders a clean tone at dBFS for the latency harness: no radio chain, so the tone starts
// in the first frame (5 ms raised-cosine ramps keep the onset sharp without a click).
func (r *Renderer) Beep(ctx context.Context, hz, seconds, dBFS float64) (Audio, error) {
	key := r.key("beep", fmt.Sprint(hz), fmt.Sprint(seconds), fmt.Sprint(dBFS))
	return r.cached(key, func(string) ([]int16, error) {
		amp := math.Pow(10, dBFS/20) * math.MaxInt16
		n := int(seconds * SampleRate)
		ramp := SampleRate * 5 / 1000
		pcm := make([]int16, n)
		for i := range pcm {
			g := 1.0
			if k := min(i, n-1-i); k < ramp {
				g = 0.5 - 0.5*math.Cos(math.Pi*float64(k)/float64(ramp))
			}
			pcm[i] = int16(g * amp * math.Sin(2*math.Pi*hz*float64(i)/SampleRate))
		}
		return pcm, nil
	})
}

// Recording renders a recorded file (any format ffmpeg reads). Unless raw, it gets the same radio
// chain as speech. The cache key covers the file content, so edits re-render.
func (r *Renderer) Recording(ctx context.Context, path string, raw bool) (Audio, error) {
	sum, err := fileSHA(path)
	if err != nil {
		return Audio{}, err
	}
	key := r.key("recording", sum, fmt.Sprint(raw))
	return r.cached(key, func(dir string) ([]int16, error) {
		if raw {
			return r.toPCM(ctx, path)
		}
		return r.radio(ctx, path, seedOf(key))
	})
}

func fileSHA(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Carrier renders seconds of open-carrier noise (a stuck squelch).
func (r *Renderer) Carrier(ctx context.Context, seconds float64) (Audio, error) {
	key := r.key("carrier", fmt.Sprint(seconds))
	return r.cached(key, func(dir string) ([]int16, error) {
		rng := rand.New(rand.NewSource(seedOf(key)))
		pcm := make([]int16, int(seconds*SampleRate))
		hum := 0.0
		for i := range pcm {
			hum = 0.05 * math.Sin(2*math.Pi*400*float64(i)/SampleRate)
			pcm[i] = int16((rng.NormFloat64()*0.18 + hum) * math.MaxInt16 * 0.8)
		}
		raw := filepath.Join(dir, "carrier.wav")
		if err := writeWAV(raw, pcm); err != nil {
			return nil, err
		}
		return r.filterOnly(ctx, raw)
	})
}

func (r *Renderer) key(parts ...string) string {
	h := sha256.New()
	h.Write([]byte(Version))
	for _, p := range parts {
		h.Write([]byte{0})
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))[:24]
}

func seedOf(key string) int64 {
	b, _ := hex.DecodeString(key[:16])
	return int64(binary.BigEndian.Uint64(b) & math.MaxInt64)
}

// cached renders once per key (safe for concurrent callers) and stores PCM + Opus in the cache.
func (r *Renderer) cached(key string, produce func(tmp string) ([]int16, error)) (Audio, error) {
	pcmPath := filepath.Join(r.CacheDir, key+".pcm")
	opusPath := filepath.Join(r.CacheDir, key+".opus")

	r.mu.Lock()
	if wg, ok := r.inflight[key]; ok {
		r.mu.Unlock()
		wg.Wait()
	} else {
		wg := &sync.WaitGroup{}
		wg.Add(1)
		r.inflight[key] = wg
		r.mu.Unlock()
		err := r.produce(pcmPath, opusPath, produce)
		r.mu.Lock()
		delete(r.inflight, key)
		r.mu.Unlock()
		wg.Done()
		if err != nil {
			return Audio{}, err
		}
	}
	return load(pcmPath, opusPath)
}

func (r *Renderer) produce(pcmPath, opusPath string, produce func(string) ([]int16, error)) error {
	if fileExists(pcmPath) && fileExists(opusPath) {
		return nil
	}
	tmp, err := os.MkdirTemp(r.CacheDir, "work-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	pcm, err := produce(tmp)
	if err != nil {
		return err
	}
	rawPath := filepath.Join(tmp, "out.pcm")
	if err := os.WriteFile(rawPath, pcmBytes(pcm), 0o644); err != nil {
		return err
	}
	opusTmp := filepath.Join(tmp, "out.opus")
	if err := r.ffmpeg(context.Background(), "-f", "s16le", "-ar", fmt.Sprint(SampleRate), "-ac", "1", "-i", rawPath,
		"-c:a", "libopus", "-b:a", "24k", "-vbr", "on", "-application", "voip", "-frame_duration", "20",
		"-map_metadata", "-1", "-fflags", "+bitexact", "-flags:a", "+bitexact", opusTmp); err != nil {
		return err
	}
	// Rename into place last so a crash never leaves a half-written cache entry.
	if err := os.Rename(rawPath, pcmPath); err != nil {
		return err
	}
	return os.Rename(opusTmp, opusPath)
}

func load(pcmPath, opusPath string) (Audio, error) {
	raw, err := os.ReadFile(pcmPath)
	if err != nil {
		return Audio{}, err
	}
	f, err := os.Open(opusPath)
	if err != nil {
		return Audio{}, err
	}
	defer f.Close()
	file, err := oggopus.Read(f)
	if err != nil {
		return Audio{}, fmt.Errorf("%s: %w", opusPath, err)
	}
	pcm := make([]int16, len(raw)/2)
	for i := range pcm {
		pcm[i] = int16(binary.LittleEndian.Uint16(raw[2*i:]))
	}
	return Audio{PCM: pcm, Packets: file.Packets}, nil
}

// radio applies the airband chain: 300-3400 Hz band-pass, compression, 150 ms key-up and 250 ms
// squelch tail, pink-noise hiss.
func (r *Renderer) radio(ctx context.Context, wav string, seed int64) ([]int16, error) {
	graph := fmt.Sprintf("[0:a]aresample=%d,aformat=channel_layouts=mono,highpass=f=300,lowpass=f=3400,"+
		"acompressor=threshold=0.1:ratio=4:attack=5:release=60,volume=1.6,adelay=150,apad=pad_dur=0.25[v];"+
		"anoisesrc=color=pink:amplitude=0.035:sample_rate=%d:seed=%d[n];"+
		"[v][n]amix=inputs=2:duration=first:normalize=0,alimiter=limit=0.89[out]", SampleRate, SampleRate, seed%1000000)
	return r.toPCM(ctx, wav, "-filter_complex", graph, "-map", "[out]")
}

func (r *Renderer) filterOnly(ctx context.Context, wav string) ([]int16, error) {
	return r.toPCM(ctx, wav, "-af", "highpass=f=300,lowpass=f=3400")
}

func (r *Renderer) toPCM(ctx context.Context, in string, filter ...string) ([]int16, error) {
	args := append([]string{"-i", in}, filter...)
	args = append(args, "-ac", "1", "-ar", fmt.Sprint(SampleRate), "-f", "s16le", "-")
	cmd := exec.CommandContext(ctx, r.FFmpeg, append([]string{"-hide_banner", "-loglevel", "error", "-nostdin"}, args...)...)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	b := out.Bytes()
	pcm := make([]int16, len(b)/2)
	for i := range pcm {
		pcm[i] = int16(binary.LittleEndian.Uint16(b[2*i:]))
	}
	return pcm, nil
}

func (r *Renderer) ffmpeg(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, r.FFmpeg, append([]string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ffmpeg: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Size() > 0
}

func pcmBytes(pcm []int16) []byte {
	b := make([]byte, 2*len(pcm))
	for i, s := range pcm {
		binary.LittleEndian.PutUint16(b[2*i:], uint16(s))
	}
	return b
}

func writeWAV(path string, pcm []int16) error {
	data := pcmBytes(pcm)
	var h bytes.Buffer
	h.WriteString("RIFF")
	_ = binary.Write(&h, binary.LittleEndian, uint32(36+len(data)))
	h.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(SampleRate), uint32(SampleRate * 2), uint16(2), uint16(16)} {
		_ = binary.Write(&h, binary.LittleEndian, v)
	}
	h.WriteString("data")
	_ = binary.Write(&h, binary.LittleEndian, uint32(len(data)))
	h.Write(data)
	return os.WriteFile(path, h.Bytes(), 0o644)
}

package render

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"math/rand"
	"os/exec"
	"strings"
	"unicode"
)

// Abstract voices used in scenario files, mapped per engine. Controllers and pilots get distinct
// voices so speaker separation has something to work with.
var sayVoices = map[string]string{
	"atc1": "Samantha", "atc2": "Fred",
	"pilot1": "Eddy (English (US))", "pilot2": "Reed (English (US))", "pilot3": "Ralph", "pilot4": "Daniel",
}

var espeakVoices = map[string]string{
	"atc1": "en-us+f3", "atc2": "en-us+m1",
	"pilot1": "en-us+m3", "pilot2": "en-us+m4", "pilot3": "en-us+m7", "pilot4": "en-gb+m2",
}

type sayEngine struct{}

func (sayEngine) Name() string { return "say" }

func (sayEngine) Speak(ctx context.Context, text, voice, out string) error {
	args := []string{"-r", "205", "-o", out, "--file-format=WAVE", "--data-format=LEI16@16000"}
	if v, ok := sayVoices[voice]; ok {
		if err := exec.CommandContext(ctx, "say", append([]string{"-v", v}, append(args, text)...)...).Run(); err == nil {
			return nil
		}
	}
	// Voice not installed on this Mac: fall back to the system voice.
	if b, err := exec.CommandContext(ctx, "say", append(args, text)...).CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, b)
	}
	return nil
}

type espeakEngine struct{}

func (espeakEngine) Name() string { return "espeak-ng" }

func (espeakEngine) Speak(ctx context.Context, text, voice, out string) error {
	v := espeakVoices[voice]
	if v == "" {
		v = "en-us"
	}
	if b, err := exec.CommandContext(ctx, "espeak-ng", "-v", v, "-s", "180", "-w", out, text).CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, b)
	}
	return nil
}

// synthEngine is a dependency-free, deterministic "voice": voiced syllables with formants and a
// pitch contour, one burst per syllable, so audio has speech-like timing and energy for squelch,
// VAD and latency tests. It is not intelligible; ASR tests need a real TTS engine.
type synthEngine struct{}

func (synthEngine) Name() string { return "synth" }

func (synthEngine) Speak(_ context.Context, text, voice, out string) error {
	h := fnv.New64a()
	h.Write([]byte(voice + "\x00" + text))
	rng := rand.New(rand.NewSource(int64(h.Sum64() & math.MaxInt64)))
	f0 := 105.0
	if strings.HasPrefix(voice, "atc") {
		f0 = 165
	}
	f0 += float64(len(voice)%4) * 12

	var pcm []int16
	silence := func(ms int) { pcm = append(pcm, make([]int16, ms*SampleRate/1000)...) }
	silence(60)
	for _, word := range strings.Fields(text) {
		syl := syllables(word)
		for s := 0; s < syl; s++ {
			n := (110 + rng.Intn(70)) * SampleRate / 1000
			formant1 := 500 + rng.Float64()*400
			formant2 := 1200 + rng.Float64()*900
			pitch := f0 * (1 + 0.08*rng.NormFloat64())
			for i := 0; i < n; i++ {
				t := float64(i) / SampleRate
				env := math.Sin(math.Pi * float64(i) / float64(n)) // syllable envelope
				var v float64
				for k := 1; k <= 18; k++ {
					fk := pitch * float64(k)
					// Two resonances shape the harmonic series like a vowel.
					amp := 1/(1+math.Pow((fk-formant1)/180, 2)) + 0.6/(1+math.Pow((fk-formant2)/250, 2))
					v += amp * math.Sin(2*math.Pi*fk*t)
				}
				pcm = append(pcm, int16(env*v*0.12*math.MaxInt16))
			}
			silence(25 + rng.Intn(30))
		}
		silence(60 + rng.Intn(50))
		if strings.HasSuffix(word, ",") {
			silence(120)
		}
	}
	silence(60)
	return writeWAV(out, pcm)
}

func syllables(word string) int {
	n, prevVowel := 0, false
	for _, r := range strings.ToLower(word) {
		v := strings.ContainsRune("aeiouy", r)
		if v && !prevVowel {
			n++
		}
		prevVowel = v
		if unicode.IsDigit(r) {
			n++
		}
	}
	if n == 0 {
		n = 1
	}
	return n
}

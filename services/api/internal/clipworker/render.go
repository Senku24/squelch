package clipworker

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/squelch/squelch/services/api/internal/store"
)

// Timeline layout for a clip: transmissions keep their order and length; silences between
// them are kept up to GapCap so a sparse 5-minute window does not become minutes of hiss.
const (
	Lead   = 500 * time.Millisecond  // silence before the first transmission
	Tail   = 800 * time.Millisecond  // after the last
	GapCap = 1500 * time.Millisecond // longest silence kept between transmissions
	hold   = 1200 * time.Millisecond // a balloon stays this long after its audio ends
)

// Placed is a transmission positioned on the clip timeline.
type Placed struct {
	Tx     store.Transmission
	Offset time.Duration // start on the clip timeline
	Dur    time.Duration
	Input  int // ffmpeg input index
}

// Layout places closed transmissions that have audio, compressing long gaps, and returns the
// clip duration.
func Layout(txs []store.Transmission) ([]Placed, time.Duration) {
	var out []Placed
	cursor := Lead
	var prevEnd time.Time
	for _, t := range txs {
		if t.EndTs == nil || t.AudioURI == nil || !t.EndTs.After(t.StartTs) {
			continue
		}
		if len(out) > 0 {
			gap := t.StartTs.Sub(prevEnd)
			if gap < 0 {
				gap = 0 // overlapping receivers: play back to back
			}
			cursor += min(gap, GapCap)
		}
		d := t.EndTs.Sub(t.StartTs)
		out = append(out, Placed{Tx: t, Offset: cursor, Dur: d, Input: len(out)})
		cursor += d
		prevEnd = *t.EndTs
	}
	if len(out) == 0 {
		return nil, 0
	}
	return out, cursor + Tail
}

// AudioArgs builds the ffmpeg arguments mixing the inputs (in order, already on disk as
// in0.ogg ...) at their offsets into a mono AAC .m4a of the clip duration.
func AudioArgs(placed []Placed, total time.Duration, out string) []string {
	args := []string{"-y", "-hide_banner", "-loglevel", "error"}
	for _, p := range placed {
		args = append(args, "-i", fmt.Sprintf("in%d.ogg", p.Input))
	}
	var f strings.Builder
	for _, p := range placed {
		fmt.Fprintf(&f, "[%d:a]aresample=48000,aformat=channel_layouts=mono,adelay=delays=%d:all=1[a%d];", p.Input, p.Offset.Milliseconds(), p.Input)
	}
	for _, p := range placed {
		fmt.Fprintf(&f, "[a%d]", p.Input)
	}
	fmt.Fprintf(&f, "amix=inputs=%d:normalize=0:dropout_transition=0,apad[mix]", len(placed))
	return append(args, "-filter_complex", f.String(), "-map", "[mix]", "-t", seconds(total),
		"-ac", "1", "-c:a", "aac", "-b:a", "64k", "-movflags", "+faststart", out)
}

// VideoArgs builds the ffmpeg arguments for the captioned square MP4: a navy page
// (color.base), the comic balloons from captions.ass, and the clip audio.
func VideoArgs(total time.Duration, audio, ass, fontsDir, out string) []string {
	vf := "ass=" + ass
	if fontsDir != "" {
		vf += ":fontsdir=" + filterEscape(fontsDir)
	}
	return []string{"-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "color=c=0x1C2440:s=1080x1080:r=30:d=" + seconds(total),
		"-i", audio, "-vf", vf, "-map", "0:v", "-map", "1:a",
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-pix_fmt", "yuv420p",
		"-c:a", "copy", "-shortest", "-movflags", "+faststart", out}
}

func seconds(d time.Duration) string { return fmt.Sprintf("%.3f", d.Seconds()) }

// filterEscape escapes a value inside an ffmpeg filter option.
func filterEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `:`, `\:`, `'`, `\'`, `,`, `\,`, `[`, `\[`, `]`, `\]`, `;`, `\;`).Replace(s)
}

// ASS colours are &HAABBGGRR, from docs/DESIGN_SYSTEM.md tokens.
const (
	assPaper   = "&H00F1F8FB" // color.paper #FBF8F1
	assInk     = "&H001B1311" // color.ink #11131B
	assShadow  = "&H00100907" // color.ink.shadow #070910
	assMuted   = "&H0075645D" // color.muted #5D6475 (words not yet spoken)
	assCyan    = "&H00CBDC33" // color.cyan #33DCCB (ATC label)
	assViolet  = "&H00FF7C8E" // color.violet #8E7CFF (pilot label)
	assOnMuted = "&H00C4B2AA" // color.onBase.muted #AAB2C4
)

var airlineCallsign = regexp.MustCompile(`^[A-Z]{3}\d{1,4}[A-Z]{0,2}$`)

// speaker is the balloon label: the feed for ATC, the airline callsign for pilots. Tail
// numbers are never used as labels (private owners).
func speaker(t store.Transmission, feedLabel string) (label, colour string) {
	switch t.SpeakerRole {
	case "atc":
		return feedLabel, assCyan
	case "pilot":
		for _, c := range t.Callsigns {
			if airlineCallsign.MatchString(c) {
				return c, assViolet
			}
		}
		return "Pilot", assViolet
	}
	return "Radio", assViolet
}

func assTime(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	cs := d.Milliseconds() / 10
	return fmt.Sprintf("%d:%02d:%02d.%02d", cs/360000, cs/6000%60, cs/100%60, cs%100)
}

// assText makes transcript text safe in an ASS event (no override blocks or escapes).
func assText(s string) string {
	return strings.NewReplacer(`\`, `/`, `{`, `(`, `}`, `)`, "\n", " ").Replace(strings.TrimSpace(s))
}

// karaoke reveals words in step with the audio ({\kf} fills muted -> ink over each word).
func karaoke(t store.Transmission) string {
	if len(t.Words) == 0 {
		return assText(t.Text)
	}
	var b strings.Builder
	cursor := 0
	for _, w := range t.Words {
		if gap := (w.T0Ms - cursor) / 10; gap > 0 {
			fmt.Fprintf(&b, `{\k%d}`, gap)
		}
		d := max((w.T1Ms-w.T0Ms)/10, 1)
		fmt.Fprintf(&b, `{\kf%d}%s `, d, assText(w.W))
		cursor = max(cursor, w.T1Ms)
	}
	return strings.TrimSpace(b.String())
}

// BuildASS writes the caption script: a header (feed and time), one comic balloon per
// transmission (ATC high, pilots low, words revealed as spoken, the previous balloon gone when
// the next starts) and the app wordmark.
func BuildASS(placed []Placed, total time.Duration, feedLabel string, from time.Time, appName string) string {
	var b strings.Builder
	b.WriteString("[Script Info]\nScriptType: v4.00+\nPlayResX: 1080\nPlayResY: 1080\nWrapStyle: 0\nScaledBorderAndShadow: yes\n\n")
	b.WriteString("[V4+ Styles]\nFormat: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\n")
	// BorderStyle 3: opaque box in OutlineColour (paper) with a hard offset shadow (ink.shadow).
	fmt.Fprintf(&b, "Style: Balloon,Inter,44,%s,%s,%s,%s,-1,0,0,0,100,100,0,0,3,20,8,5,100,100,0,1\n", assInk, assMuted, assPaper, assShadow)
	fmt.Fprintf(&b, "Style: Speaker,Bangers,40,%s,%s,%s,%s,0,0,0,0,100,100,1,0,3,10,6,5,100,100,0,1\n", assInk, assInk, assCyan, assShadow)
	fmt.Fprintf(&b, "Style: Header,Bangers,60,%s,%s,%s,%s,0,0,0,0,100,100,1,0,1,0,4,8,60,60,70,1\n", assPaper, assPaper, assShadow, assShadow)
	fmt.Fprintf(&b, "Style: Footer,Bangers,40,%s,%s,%s,%s,0,0,0,0,100,100,2,0,1,0,0,2,60,60,50,1\n", assOnMuted, assOnMuted, assShadow, assShadow)
	b.WriteString("\n[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n")
	end := assTime(total)
	fmt.Fprintf(&b, "Dialogue: 0,0:00:00.00,%s,Header,,0,0,0,,%s\n", end, assText(feedLabel+"  "+from.UTC().Format("02 Jan 2006 15:04 UTC")))
	fmt.Fprintf(&b, "Dialogue: 0,0:00:00.00,%s,Footer,,0,0,0,,%s\n", end, assText(appName))
	for i, p := range placed {
		stop := p.Offset + p.Dur + hold
		if i+1 < len(placed) && placed[i+1].Offset < stop {
			stop = placed[i+1].Offset
		}
		if stop > total {
			stop = total
		}
		x, labelY, textY := 540, 250, 380 // ATC: upper balloon
		if p.Tx.SpeakerRole != "atc" {
			labelY, textY = 640, 770 // pilot or unknown: lower balloon
		}
		label, colour := speaker(p.Tx, feedLabel)
		fmt.Fprintf(&b, "Dialogue: 1,%s,%s,Speaker,,0,0,0,,{\\an5\\pos(%d,%d)\\3c%s\\fad(120,120)}%s\n",
			assTime(p.Offset), assTime(stop), x, labelY, colour, assText(label))
		text := karaoke(p.Tx)
		if text == "" {
			text = "· · ·"
		}
		fmt.Fprintf(&b, "Dialogue: 1,%s,%s,Balloon,,0,0,0,,{\\an5\\pos(%d,%d)\\fad(120,120)}%s\n",
			assTime(p.Offset), assTime(stop), x, textY, text)
	}
	return b.String()
}

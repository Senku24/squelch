package follow

import (
	"regexp"
	"strconv"
	"strings"
)

// Handoff is a parsed controller instruction to change frequency (§2.2).
type Handoff struct {
	Found           bool   // "contact|monitor <facility> <freq>"
	Facility        string // tower | ground | approach | departure | center | clearance | ramp | "" (unnamed)
	FreqKHz         int    // full frequency, 0 when not given
	Abbrev          string // decimals of an abbreviated frequency ("point eight" -> "8"), "" otherwise
	FrequencyChange bool   // "frequency change approved" (no named frequency)
}

var spokenDigits = map[string]string{
	"zero": "0", "oh": "0", "one": "1", "two": "2", "three": "3", "tree": "3", "four": "4", "fower": "4",
	"five": "5", "fife": "5", "six": "6", "seven": "7", "eight": "8", "nine": "9", "niner": "9",
}

var facilityWords = map[string]string{
	"tower": "tower", "ground": "ground", "approach": "approach", "departure": "departure", "center": "center",
	"centre": "center", "clearance": "clearance", "delivery": "clearance", "ramp": "ramp", "radar": "approach",
}

// normalizeSpoken lowercases, turns spoken digits into digits, joins digit runs and "point" /
// "decimal" between them: "one two zero point five" -> "120.5".
func normalizeSpoken(text string) []string {
	text = strings.ToLower(text)
	text = strings.NewReplacer(",", " ", ";", " ", "!", " ", "?", " ").Replace(text)
	var out []string
	for _, w := range strings.Fields(text) {
		w = strings.Trim(w, ".'\"")
		if w == "" {
			continue
		}
		if d, ok := spokenDigits[w]; ok {
			w = d
		}
		if w == "point" || w == "decimal" {
			w = "."
		}
		n := len(out)
		switch {
		case n > 0 && isNumeric(w) && isNumeric(out[n-1]) && !(strings.Contains(w, ".") && strings.Contains(out[n-1], ".")) && w != ".":
			out[n-1] += w
		case w == "." && (n == 0 || !strings.Contains(out[n-1], ".")):
			if n > 0 && isDigits(out[n-1]) {
				out[n-1] += "."
			} else {
				out = append(out, ".")
			}
		default:
			out = append(out, w)
		}
	}
	return out
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// isNumeric accepts digits with at most one '.' (including a leading or trailing one).
func isNumeric(s string) bool {
	if s == "" || strings.Count(s, ".") > 1 {
		return false
	}
	digits := 0
	for _, r := range s {
		if r == '.' {
			continue
		}
		if r < '0' || r > '9' {
			return false
		}
		digits++
	}
	return digits > 0 || s == "."
}

var freqRe = regexp.MustCompile(`^(1[1-3][0-9])(?:\.([0-9]{1,3}))?$`)
var abbrevRe = regexp.MustCompile(`^\.([0-9]{1,3})$`)

// ParseFrequency converts "120.5" / "135.65" / "118.275" to kHz (airband 118.000-136.990).
func ParseFrequency(s string) (int, bool) {
	m := freqRe.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	mhz, _ := strconv.Atoi(m[1])
	dec := (m[2] + "000")[:3]
	k, _ := strconv.Atoi(dec)
	khz := mhz*1000 + k
	return khz, khz >= 118000 && khz <= 136990
}

// ParseHandoff finds "contact|monitor [name...] <facility> [on] <freq>" in a transcript.
func ParseHandoff(text string) Handoff {
	toks := normalizeSpoken(text)
	var h Handoff
	for i := 0; i < len(toks); i++ {
		if toks[i] == "frequency" && i+2 < len(toks) && toks[i+1] == "change" && strings.HasPrefix(toks[i+2], "approv") {
			h.FrequencyChange = true
		}
		if toks[i] != "contact" && toks[i] != "monitor" {
			continue
		}
		var cur Handoff
		for j := i + 1; j < len(toks) && j <= i+6; j++ {
			t := toks[j]
			if f, ok := facilityWords[t]; ok && cur.Facility == "" {
				cur.Facility = f
				continue
			}
			if khz, ok := ParseFrequency(t); ok {
				cur.FreqKHz = khz
				break
			}
			if m := abbrevRe.FindStringSubmatch(t); m != nil {
				cur.Abbrev = m[1]
				break
			}
			if t == "contact" || t == "monitor" {
				break
			}
		}
		if cur.FreqKHz > 0 || cur.Abbrev != "" || cur.Facility != "" {
			cur.Found = true
			cur.FrequencyChange = h.FrequencyChange
			return cur
		}
	}
	return h
}

// NormalizeCallsign uppercases and strips everything but letters and digits.
func NormalizeCallsign(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ResolveHandoff maps a heard handoff to a decision: a carried feed (nearest facility using
// that frequency) or, when the frequency is not carried, a gap decision naming it.
func (x *Index) ResolveHandoff(h Handoff, p Position, from *Facility) (Decision, bool) {
	if !h.Found {
		return Decision{}, false
	}
	type cand struct {
		f  *Facility
		fd *Feed
		d  float64
	}
	dist := func(f *Facility) float64 {
		if !f.HasPoint {
			return 1e9
		}
		return DistanceNM(p.Lat, p.Lon, f.Lat, f.Lon)
	}
	var best *cand
	consider := func(f *Facility, fd *Feed) {
		c := cand{f, fd, dist(f)}
		if c.d > 400 {
			return // the same frequency is reused far away
		}
		if best == nil || c.d < best.d {
			best = &c
		}
	}
	for _, f := range x.Facilities {
		for _, fd := range x.byFac[f.ID] {
			switch {
			case h.FreqKHz > 0:
				if abs(fd.KHz-h.FreqKHz) <= freqToleranceKHz {
					consider(f, fd)
				}
			case h.Abbrev != "":
				dec := strconv.Itoa(1000 + fd.KHz%1000)[1:]
				if strings.HasPrefix(dec, h.Abbrev) && (h.Facility == "" || fd.Kind == h.Facility) && (from == nil || f.AirportICAO == "" || from.AirportICAO == "" || f.AirportICAO == from.AirportICAO) {
					consider(f, fd)
				}
			case h.Facility != "":
				if fd.Kind == h.Facility && (from == nil || from.AirportICAO == "" || f.AirportICAO == from.AirportICAO) {
					consider(f, fd)
				}
			}
		}
	}
	if best != nil {
		return Decision{Facility: best.f, Role: best.fd.Kind, Feed: best.fd, Covered: true, Label: best.fd.Label, FreqKHz: best.fd.KHz}, true
	}
	// Not carried: name the frequency from facility data when we know it.
	if h.FreqKHz > 0 {
		var bf *Facility
		label := ""
		bd := 1e9
		for _, f := range x.Facilities {
			for _, fr := range f.Freqs {
				if abs(fr.KHz-h.FreqKHz) <= freqToleranceKHz && dist(f) < bd {
					bf, bd, label = f, dist(f), fr.Label
				}
			}
			for _, s := range f.Sectors {
				if s.FreqKHz > 0 && abs(s.FreqKHz-h.FreqKHz) <= freqToleranceKHz && dist(f) < bd {
					bf, bd, label = f, dist(f), s.Name
				}
			}
		}
		if label == "" {
			label = titleCase(h.Facility)
		}
		return Decision{Facility: bf, Role: h.Facility, Covered: true, Label: strings.TrimSpace(label + " " + FormatMHz(h.FreqKHz)), FreqKHz: h.FreqKHz, Sector: "freq:" + strconv.Itoa(h.FreqKHz)}, true
	}
	return Decision{}, false
}

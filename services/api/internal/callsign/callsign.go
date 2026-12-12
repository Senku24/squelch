// Package callsign maps what people type to ATC callsigns using the airline telephony table
// (data/telephony.csv, loaded into the airline table): "UA 574" and "United 574" both mean
// UAL574 (docs/BUSINESS_LOGIC.md §9), and back again for display (UAL574 -> "UA 574").
package callsign

import (
	"regexp"
	"strings"
)

// Airline is one telephony row.
type Airline struct {
	ICAO      string // UAL
	IATA      string // UA (may be empty)
	Telephony string // UNITED
}

// Directory resolves flight numbers and telephony to callsigns.
type Directory struct {
	byIATA      map[string][]string // IATA -> ICAO designators (IATA codes are not unique)
	byTelephony map[string]string   // telephony without spaces -> ICAO
	byICAO      map[string]Airline
}

// NewDirectory indexes airlines.
func NewDirectory(airlines []Airline) *Directory {
	d := &Directory{byIATA: map[string][]string{}, byTelephony: map[string]string{}, byICAO: map[string]Airline{}}
	for _, a := range airlines {
		a.ICAO, a.IATA, a.Telephony = strings.ToUpper(a.ICAO), strings.ToUpper(a.IATA), strings.ToUpper(a.Telephony)
		d.byICAO[a.ICAO] = a
		if a.IATA != "" {
			d.byIATA[a.IATA] = append(d.byIATA[a.IATA], a.ICAO)
		}
		if t := squash(a.Telephony); t != "" {
			d.byTelephony[t] = a.ICAO
		}
	}
	return d
}

func squash(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		case r >= 'a' && r <= 'z':
			return r - 'a' + 'A'
		}
		return -1
	}, s)
}

var (
	icaoForm = regexp.MustCompile(`^([A-Z]{3})(\d{1,4}[A-Z]{0,2})$`)
	iataForm = regexp.MustCompile(`^([A-Z0-9]{2})(\d{1,4}[A-Z]?)$`)
	wordForm = regexp.MustCompile(`^([A-Z]{3,})(\d{1,4}[A-Z]{0,2})$`)
)

// Normalize uppercases q and drops spaces, dashes and other punctuation.
func Normalize(q string) string { return squash(q) }

// Candidates returns the exact callsigns q may mean, best first: q itself when it has the
// shape of an ICAO callsign, the flight number mapped through IATA ("UA574" -> "UAL574") and
// the spoken telephony ("UNITED574" -> "UAL574"). Leading zeros of the flight number are
// dropped as ATC does ("UA0574" -> "UAL574").
func (d *Directory) Candidates(q string) []string {
	q = squash(q)
	var out []string
	add := func(c string) {
		for _, x := range out {
			if x == c {
				return
			}
		}
		out = append(out, c)
	}
	if icaoForm.MatchString(q) {
		add(q)
	}
	if d == nil {
		return out
	}
	if m := iataForm.FindStringSubmatch(q); m != nil && strings.ContainsAny(m[1], "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		for _, icao := range d.byIATA[m[1]] {
			add(icao + trimZeros(m[2]))
		}
	}
	if m := wordForm.FindStringSubmatch(q); m != nil {
		if icao, ok := d.byTelephony[m[1]]; ok {
			add(icao + trimZeros(m[2]))
		}
		if _, ok := d.byICAO[m[1]]; ok && len(m[1]) == 3 {
			add(m[1] + trimZeros(m[2]))
		}
	}
	return out
}

func trimZeros(n string) string {
	t := strings.TrimLeft(n, "0")
	if t == "" || t[0] < '0' || t[0] > '9' {
		return n // all zeros, or zeros before a letter suffix only: keep as typed
	}
	return t
}

// FlightNumber renders a callsign as a marketing flight number ("UAL574" -> "UA 574"); empty
// when the airline has no IATA code or the callsign is not an airline callsign.
func (d *Directory) FlightNumber(cs string) string {
	if d == nil {
		return ""
	}
	m := icaoForm.FindStringSubmatch(strings.ToUpper(strings.TrimSpace(cs)))
	if m == nil {
		return ""
	}
	a, ok := d.byICAO[m[1]]
	if !ok || a.IATA == "" {
		return ""
	}
	return a.IATA + " " + m[2]
}

// Registrations returns the registration spellings q may mean: as typed, and with the
// national prefix dash restored for Canadian marks ("CGABC" -> "C-GABC").
func Registrations(q string) []string {
	q = strings.ToUpper(strings.TrimSpace(strings.ReplaceAll(q, " ", "")))
	if q == "" {
		return nil
	}
	out := []string{q}
	if len(q) == 5 && q[0] == 'C' && (q[1] == 'F' || q[1] == 'G') {
		out = append(out, "C-"+q[1:])
	}
	if strings.HasPrefix(q, "C-") {
		out = append(out, strings.Replace(q, "-", "", 1))
	}
	return out
}

package callsign

import (
	"slices"
	"testing"
)

func dir() *Directory {
	return NewDirectory([]Airline{
		{ICAO: "UAL", IATA: "UA", Telephony: "UNITED"},
		{ICAO: "ACA", IATA: "AC", Telephony: "AIR CANADA"},
		{ICAO: "IGO", IATA: "6E", Telephony: "IFLY"},
		{ICAO: "BAW", IATA: "BA", Telephony: "SPEEDBIRD"},
	})
}

func TestCandidates(t *testing.T) {
	d := dir()
	for q, want := range map[string][]string{
		"UA 574":         {"UAL574"},
		"ua574":          {"UAL574"},
		"UAL574":         {"UAL574"},
		"United 574":     {"UAL574"},
		"UA0574":         {"UAL574"},
		"Air Canada 101": {"ACA101"},
		"6E 123":         {"IGO123"},
		"Speedbird 9":    {"BAW9"},
		"SFO":            nil,
		"N37513":         nil,
		"KSFO":           nil,
	} {
		if got := d.Candidates(q); !slices.Equal(got, want) {
			t.Errorf("Candidates(%q) = %v, want %v", q, got, want)
		}
	}
}

func TestFlightNumber(t *testing.T) {
	d := dir()
	for cs, want := range map[string]string{"UAL574": "UA 574", "ACA101": "AC 101", "N37513": "", "XYZ12": "", "": ""} {
		if got := d.FlightNumber(cs); got != want {
			t.Errorf("FlightNumber(%q) = %q, want %q", cs, got, want)
		}
	}
	var nilDir *Directory
	if nilDir.FlightNumber("UAL574") != "" || len(nilDir.Candidates("UA574")) != 0 {
		t.Error("nil directory must map nothing but ICAO-shaped input")
	}
	if got := nilDir.Candidates("UAL574"); !slices.Equal(got, []string{"UAL574"}) {
		t.Errorf("nil directory Candidates(UAL574) = %v", got)
	}
}

func TestRegistrations(t *testing.T) {
	if got := Registrations("cgabc"); !slices.Equal(got, []string{"CGABC", "C-GABC"}) {
		t.Errorf("got %v", got)
	}
	if got := Registrations("C-GABC"); !slices.Equal(got, []string{"C-GABC", "CGABC"}) {
		t.Errorf("got %v", got)
	}
	if got := Registrations("N37513"); !slices.Equal(got, []string{"N37513"}) {
		t.Errorf("got %v", got)
	}
}

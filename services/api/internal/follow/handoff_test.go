package follow

import "testing"

func TestParseHandoff(t *testing.T) {
	cases := []struct {
		in   string
		want Handoff
	}{
		{"United five seventy four, contact San Francisco tower one two zero point five, good day.", Handoff{Found: true, Facility: "tower", FreqKHz: 120500}},
		{"UAL574 contact NorCal approach 135.65", Handoff{Found: true, Facility: "approach", FreqKHz: 135650}},
		{"United five seventy four, right on Foxtrot, contact ground point eight.", Handoff{Found: true, Facility: "ground", Abbrev: "8"}},
		{"Delta 12, monitor tower 118.275", Handoff{Found: true, Facility: "tower", FreqKHz: 118275}},
		{"Southwest 1919, contact Oakland center on one three two decimal eight", Handoff{Found: true, Facility: "center", FreqKHz: 132800}},
		{"N123AB frequency change approved", Handoff{FrequencyChange: true}},
		{"Cleared to land two eight left, United five seventy four.", Handoff{}},
		{"descend and maintain three thousand", Handoff{}},
	}
	for _, c := range cases {
		if got := ParseHandoff(c.in); got != c.want {
			t.Errorf("%q: got %+v want %+v", c.in, got, c.want)
		}
	}
}

func TestParseFrequency(t *testing.T) {
	for in, want := range map[string]int{"120.5": 120500, "135.65": 135650, "118.275": 118275, "121": 121000} {
		if got, ok := ParseFrequency(in); !ok || got != want {
			t.Errorf("%s: %d %v", in, got, ok)
		}
	}
	for _, bad := range []string{"137.5", "108.2", "12.5", "abc"} {
		if _, ok := ParseFrequency(bad); ok {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestNormalizeCallsign(t *testing.T) {
	if NormalizeCallsign(" ual 574 ") != "UAL574" || NormalizeCallsign("C-FABC") != "CFABC" {
		t.Fatal("normalise")
	}
}

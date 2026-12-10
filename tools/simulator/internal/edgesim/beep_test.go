package edgesim

import (
	"reflect"
	"testing"
)

func TestBeepHz(t *testing.T) {
	for i, want := range map[int]float64{0: 700, 1: 850, 7: 1750, 8: 700, 13: 1450} {
		if got := BeepHz(i); got != want {
			t.Errorf("BeepHz(%d) = %v, want %v", i, got, want)
		}
	}
}

func TestBeepTimes(t *testing.T) {
	cases := []struct {
		name               string
		busy               []window
		offset, dur, every int64
		want               []int64
	}{
		{"free feed", nil, 0, 20000, 5000, []int64{5000, 10000, 15000}},
		{"delayed past a carrier", []window{{4000, 6000}}, 0, 20000, 5000, []int64{6300, 10000, 15000}},
		{"carrier just after slot", []window{{5100, 5500}}, 0, 20000, 5000, []int64{5800, 10000, 15000}},
		{"skipped when pushed past next slot", []window{{4000, 10500}}, 0, 20000, 5000, []int64{10800, 15000}},
		{"skipped at loop end", nil, 0, 10200, 5000, []int64{5000}},
		{"second loop continues the run clock", nil, 12000, 12000, 5000, []int64{3000, 8000}},
	}
	for _, c := range cases {
		got := beepTimes(c.busy, c.offset, c.dur, c.every, 320)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

package httpapi

import (
	"testing"
	"time"

	"github.com/squelch/squelch/services/api/internal/store"
)

func TestRendition(t *testing.T) {
	home, other := "home", "other"
	free, premium := store.Tier{}, store.Tier{Premium: true, Product: "monthly"}
	cases := []struct {
		tier store.Tier
		home *string
		feed string
		want string
	}{
		{free, &home, home, "rt"},
		{free, &home, other, "d60"},
		{free, nil, other, "d60"},
		{premium, nil, other, "rt"},
		{premium, &home, other, "rt"},
	}
	for _, c := range cases {
		if got := Rendition(c.tier, c.home, c.feed); got != c.want {
			t.Errorf("Rendition(%+v, %v, %s) = %s, want %s", c.tier, c.home, c.feed, got, c.want)
		}
	}
}

func TestReplayWindow(t *testing.T) {
	day, month := 24*time.Hour, 30*24*time.Hour
	for tier, want := range map[store.Tier]time.Duration{
		{}: day, {Premium: true, Product: "monthly"}: day, {Premium: true, Product: "flight_pass"}: day,
		{Premium: true, Product: "annual"}: month, {Premium: true, Product: "student_annual"}: month,
	} {
		if got := ReplayWindow(tier); got != want {
			t.Errorf("ReplayWindow(%+v) = %v, want %v", tier, got, want)
		}
	}
}

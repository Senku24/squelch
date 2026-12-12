package config

import (
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func base() map[string]string {
	return map[string]string{"DATABASE_URL": "postgres://x", "KAFKA_BROKERS": "a:9092, b:9092"}
}

func TestDefaults(t *testing.T) {
	c, err := Load(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Brokers) != 2 || c.Group != "fusion" || c.RawTopic != "positions.raw" || c.FusedTopic != "positions.fused" ||
		c.StaleAfter != time.Minute || c.ADSBLolBase != "https://api.adsb.lol" || len(c.ADSBLolAreas) != 0 ||
		c.LADDHour != 3 || c.LADDMinute != 30 || c.MetricsAddr != "127.0.0.1:9114" {
		t.Fatalf("%+v", c)
	}
	if got := c.PollInterval(); got != 12*time.Second {
		t.Fatalf("7200/day over one day: %v", got)
	}
}

func TestAreasAndBudget(t *testing.T) {
	m := base()
	m["ADSBLOL_AREAS"] = "KSFO:37.6213,-122.3790,40; KJFK:40.6413,-73.7781,60"
	m["ADSBLOL_DAILY_BUDGET"] = "360000"
	c, err := Load(env(m))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.ADSBLolAreas) != 2 || c.ADSBLolAreas[1].Name != "KJFK" || c.ADSBLolAreas[1].RadiusNM != 60 {
		t.Fatalf("%+v", c.ADSBLolAreas)
	}
	if c.PollInterval() != 5*time.Second {
		t.Fatalf("min interval not applied: %v", c.PollInterval())
	}
}

func TestRejects(t *testing.T) {
	cases := map[string]map[string]string{
		"missing db":      {"KAFKA_BROKERS": "a:1"},
		"missing brokers": {"DATABASE_URL": "postgres://x"},
		"bad area":        {"ADSBLOL_AREAS": "KSFO:37.6,-122.3"},
		"radius too big":  {"ADSBLOL_AREAS": "KSFO:37.6,-122.3,400"},
		"opensky":         {"ADSBLOL_BASE_URL": "https://opensky-network.org/api"},
		"adsbx":           {"ADSBLOL_BASE_URL": "https://gateway.adsbexchange.com"},
		"airplanes.live":  {"ADSBLOL_BASE_URL": "https://api.airplanes.live"},
		"bad duration":    {"FUSION_STALE_AFTER": "soon"},
		"bad budget":      {"ADSBLOL_DAILY_BUDGET": "0"},
		"bad ladd time":   {"LADD_REFRESH_AT": "25:00"},
		"plain http ladd": {"LADD_SOURCE": "http://example.test/ladd.csv"},
	}
	for name, extra := range cases {
		m := base()
		if name == "missing db" || name == "missing brokers" {
			m = map[string]string{}
		}
		for k, v := range extra {
			m[k] = v
		}
		if _, err := Load(env(m)); err == nil {
			t.Errorf("%s: accepted", name)
		} else if name == "opensky" && !strings.Contains(err.Error(), "not allowed") {
			t.Errorf("opensky error: %v", err)
		}
	}
}

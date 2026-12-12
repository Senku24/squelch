package fanout

import (
	"testing"

	contracts "github.com/squelch/squelch/packages/contracts/go"
)

func TestRoute(t *testing.T) {
	var tx, tr, at, ev, fo int
	r := &Router{
		TxClosed:       []func(contracts.TopicTransmissionClosed){func(contracts.TopicTransmissionClosed) { tx++ }, func(contracts.TopicTransmissionClosed) { tx++ }},
		Transcript:     []func(contracts.TopicTranscript){func(contracts.TopicTranscript) { tr++ }},
		Attribution:    func(m contracts.TopicAttribution) { at++; _ = m },
		EventConfirmed: []func(contracts.TopicEventConfirmed){func(contracts.TopicEventConfirmed) { ev++ }},
		FollowChange:   func(contracts.TopicFollowChange) { fo++ },
	}
	cases := []struct {
		topic, body string
		ok          bool
	}{
		{"transmissions.closed", `{"transmission_id":"t","feed_id":"f","start_ts":"2026-01-01T00:00:00Z","end_ts":"2026-01-01T00:00:02Z"}`, true},
		{"transmissions.closed", `{"feed_id":"f"}`, false},
		{"transcripts", `{"transmission_id":"t","feed_id":"f","words":[]}`, true},
		{"attributions", `{"transmission_id":"t","feed_id":"f","icao24":null,"score":0}`, true},
		{"attributions", `not json`, false},
		{"events.confirmed", `{"id":"0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b","status":"published"}`, true},
		{"events.confirmed", `{"status":"published"}`, false},
		{"follow.changes", `{"icao24":"a4c2f1","state":"tuned"}`, true},
		{"feed.health", `{"feed_id":"f","state":"live","last_packet_at":"2026-01-01T00:00:00Z"}`, true}, // nil handler is fine
		{"unknown.topic", `{}`, false},
	}
	for _, c := range cases {
		if got := r.Route(c.topic, []byte(c.body)); got != c.ok {
			t.Errorf("%s %s: got %v", c.topic, c.body, got)
		}
	}
	if tx != 2 || tr != 1 || at != 1 || ev != 1 || fo != 1 {
		t.Fatalf("handler calls tx=%d tr=%d at=%d ev=%d fo=%d", tx, tr, at, ev, fo)
	}
}

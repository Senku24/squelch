package ws

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	contracts "github.com/squelch/squelch/packages/contracts/go"
)

const liveFeed = "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b"

func liveHub(t *testing.T) *Hub {
	t.Helper()
	return New(Config{}, nil, &fakeStore{}, fakePositions{}, nil)
}

func liveSub(h *Hub, premium bool, delay time.Duration, airport string) (*conn, *sub) {
	c := h.newConn("u", nil)
	h.add(c)
	s := &sub{id: "s1", channel: "feed", feedID: liveFeed, premium: premium, delay: delay, airport: airport}
	c.subs[s.id] = s
	h.live.idx.addSub(c, s)
	return c, s
}

func drain(c *conn) []map[string]any {
	var out []map[string]any
	for {
		select {
		case f := <-c.live:
			var m map[string]any
			_ = json.Unmarshal(f.b, &m)
			out = append(out, m)
		case f := <-c.ctrl:
			var m map[string]any
			_ = json.Unmarshal(f.b, &m)
			out = append(out, m)
		default:
			return out
		}
	}
}

func transcript(tx string) contracts.TopicTranscript {
	return contracts.TopicTranscript{TransmissionID: tx, FeedID: liveFeed, Text: "united five seventy four",
		Words: []contracts.WordTiming{{W: "united", T0Ms: 0, T1Ms: 400}}, SpeakerRole: "atc", ModelVersion: "m1", Rank: 1}
}

func TestCaptionTiers(t *testing.T) {
	h := liveHub(t)
	now := time.Now()
	prem, _ := liveSub(h, true, 0, "KSFO")
	free, _ := liveSub(h, false, 60*time.Second, "KSFO")
	h.dispatch(now, liveMsg{kTx, contracts.TopicTransmissionClosed{TransmissionID: "t1", FeedID: liveFeed, StartTs: now.Add(-3 * time.Second), EndTs: now}})
	h.dispatch(now, liveMsg{kFinal, transcript("t1")})
	h.dispatch(now, liveMsg{kFinal, transcript("t2")})

	got := drain(prem)
	if len(got) != 2 || got[0]["type"] != "caption" || got[0]["final"] != true || got[0]["sub_id"] != "s1" {
		t.Fatalf("premium got %v", got)
	}
	got = drain(free)
	if len(got) != 1 || got[0]["type"] != "upgrade_required" || got[0]["feature"] != "captions" {
		t.Fatalf("free must get exactly one upgrade_required, got %v", got)
	}

	// A lower-ranked transcript after a better one is not re-sent; partials after final neither.
	h.dispatch(now, liveMsg{kFinal, contracts.TopicTranscript{TransmissionID: "t1", FeedID: liveFeed, Rank: 0}})
	h.dispatch(now, liveMsg{kPartial, contracts.TopicTranscriptPartial{TransmissionID: "t1", FeedID: liveFeed}})
	if got := drain(prem); len(got) != 0 {
		t.Fatalf("stale caption re-sent: %v", got)
	}
}

func TestCaptionsShedFirst(t *testing.T) {
	h := liveHub(t)
	prem, _ := liveSub(h, true, 0, "KSFO")
	h.live.shed.Store(1)
	h.dispatch(time.Now(), liveMsg{kFinal, transcript("t1")})
	h.dispatch(time.Now(), liveMsg{kPartial, contracts.TopicTranscriptPartial{TransmissionID: "t9", FeedID: liveFeed}})
	if got := drain(prem); len(got) != 0 {
		t.Fatalf("captions must be shed, got %v", got)
	}
	icao := "a4c2f1"
	h.dispatch(time.Now(), liveMsg{kAttr, contracts.TopicAttribution{TransmissionID: "t1", FeedID: liveFeed, Icao24: &icao, Score: 0.9}})
	if got := drain(prem); len(got) != 1 || got[0]["type"] != "highlight" {
		t.Fatalf("highlights survive caption shedding, got %v", got)
	}
}

func TestHighlightDelayAndBlocked(t *testing.T) {
	h := liveHub(t)
	now := time.Now()
	prem, _ := liveSub(h, true, 0, "KSFO")
	free, _ := liveSub(h, false, 60*time.Second, "KSFO")
	h.dispatch(now, liveMsg{kTx, contracts.TopicTransmissionClosed{TransmissionID: "t1", FeedID: liveFeed, StartTs: now.Add(-4 * time.Second), EndTs: now}})
	h.dispatch(now, liveMsg{kFinal, contracts.TopicTranscript{TransmissionID: "t1", FeedID: liveFeed, SpeakerRole: "pilot", Rank: 1}})
	_ = drain(prem)
	_ = drain(free)

	icao := "A4C2F1"
	h.dispatch(now, liveMsg{kAttr, contracts.TopicAttribution{TransmissionID: "t1", FeedID: liveFeed, Icao24: &icao, Score: 0.93}})
	got := drain(prem)
	if len(got) != 1 || got[0]["state"] != "transmitting" || got[0]["icao24"] != "a4c2f1" {
		t.Fatalf("premium highlight %v", got)
	}
	if got := drain(free); len(got) != 0 {
		t.Fatalf("free must wait 60 s, got %v", got)
	}
	h.runDelayed(now.Add(4 * time.Second))
	if got := drain(prem); len(got) != 1 || got[0]["state"] != "ended" {
		t.Fatalf("ended after the transmission's duration, got %v", got)
	}
	h.runDelayed(now.Add(60 * time.Second))
	if got := drain(free); len(got) != 1 || got[0]["state"] != "transmitting" {
		t.Fatalf("free delayed highlight %v", got)
	}
	h.runDelayed(now.Add(64 * time.Second))
	if got := drain(free); len(got) != 1 || got[0]["state"] != "ended" {
		t.Fatalf("free delayed ended %v", got)
	}

	// Blocked aircraft: no anchor (icao24 null), never the blocked id.
	blocked := "a81c3e"
	h.dispatch(now, liveMsg{kAttr, contracts.TopicAttribution{TransmissionID: "t2", FeedID: liveFeed, Icao24: &blocked, Score: 0.99}})
	got = drain(prem)
	if len(got) != 1 || got[0]["icao24"] != nil || got[0]["state"] != "addressed" {
		t.Fatalf("blocked must be forced to null, got %v", got)
	}
}

func TestEventAndFeedStatusFanout(t *testing.T) {
	h := liveHub(t)
	now := time.Now()
	sfo, _ := liveSub(h, false, 60*time.Second, "KSFO")
	other := h.newConn("u2", nil)
	h.add(other)
	os := &sub{id: "s1", channel: "feed", feedID: uuid.NewString(), airport: "KJFK"}
	other.subs["s1"] = os
	h.live.idx.addSub(other, os)

	pub, cand, ap := contracts.EventStatus("published"), contracts.EventStatus("candidate"), "KSFO"
	id := uuid.New()
	h.dispatch(now, liveMsg{kEvent, contracts.Event{Id: &id, Status: &cand, AirportIcao: &ap}})
	h.dispatch(now, liveMsg{kEvent, contracts.Event{Id: &id, Status: &pub, AirportIcao: &ap}})
	got := drain(sfo)
	if len(got) != 1 || got[0]["type"] != "event" {
		t.Fatalf("only published events reach airport subscribers, got %v", got)
	}
	if got := drain(other); len(got) != 0 {
		t.Fatalf("other airport got %v", got)
	}

	h.dispatch(now, liveMsg{kHealth, contracts.TopicFeedHealth{FeedID: liveFeed, State: "degraded", LastPacketAt: now}})
	got = drain(sfo)
	if len(got) != 1 || got[0]["type"] != "feed_status" || got[0]["listeners"] != float64(1) || got[0]["state"] != "degraded" {
		t.Fatalf("feed_status %v", got)
	}
}

func TestDropFeedOnKill(t *testing.T) {
	h := liveHub(t)
	c, _ := liveSub(h, true, 0, "KSFO")
	h.dropFeed(liveFeed)
	if len(c.subs) != 0 || h.live.idx.count(liveFeed) != 0 {
		t.Fatal("subscription to a killed feed must be dropped")
	}
	if got := drain(c); len(got) != 1 || got[0]["type"] != "error" {
		t.Fatalf("client must be told, got %v", got)
	}
}

func TestShedLevels(t *testing.T) {
	h := New(Config{ShedCaptionsConns: 1, ShedPositionsConns: 3}, nil, &fakeStore{}, fakePositions{}, nil)
	if h.updateShed(1) != 0 || h.updateShed(2) != 1 || h.updateShed(4) != 2 {
		t.Fatal("shed thresholds")
	}
	h.flagShed.Store(1)
	if h.updateShed(0) != 1 {
		t.Fatal("flag forces shedding")
	}
}

func TestFollowFanout(t *testing.T) {
	h := liveHub(t)
	c := h.newConn("u", nil)
	h.add(c)
	h.live.idx.setFollow(c, "a4c2f1", true)
	c.follows["a4c2f1"] = followRef{deadline: time.Now().Add(time.Minute)}
	h.dispatch(time.Now(), liveMsg{kFollow, contracts.FollowState{Icao24: "a4c2f1", State: "tuned"}})
	if got := drain(c); len(got) != 1 || got[0]["type"] != "follow" || got[0]["state"] != "tuned" {
		t.Fatalf("follow %v", got)
	}
	h.expireFollows(time.Now().Add(2*time.Minute), []*conn{c})
	if got := drain(c); len(got) != 1 || got[0]["feature"] != "follow" {
		t.Fatalf("free follow expiry must prompt upgrade, got %v", got)
	}
	h.dispatch(time.Now(), liveMsg{kFollow, contracts.FollowState{Icao24: "a4c2f1", State: "tuned"}})
	if got := drain(c); len(got) != 0 {
		t.Fatalf("expired follow still delivered: %v", got)
	}
}

from datetime import timedelta

import pytest
from _scenarios import load, positions

from squelch_asr.events.models import EventType
from squelch_asr.events.rules import PositionTracker, match_transcript
from squelch_asr.events.text import normalize


def types(text, conflict=None):
    return [h.type for h in match_transcript(text, conflict)]


def test_mayday_bird_strike_scenario_texts():
    sc = load("mayday_bird_strike")
    hits = {tx.at: types(tx.text) for tx in sc.transmissions}
    assert hits[88] == [EventType.EMERGENCY, EventType.BIRD_STRIKE]
    assert hits[99] == [EventType.EMERGENCY]  # "roger mayday"
    # "expect emergency traffic", "equipment is standing by", and "hold position" with no runway
    # conflict are not triggers.
    assert {at for at, h in hits.items() if h} == {88, 99}


def test_go_around_scenario_texts():
    sc = load("go_around")
    hits = {tx.at: types(tx.text) for tx in sc.transmissions}
    assert hits[88] == [EventType.GO_AROUND]
    assert hits[94] == [EventType.GO_AROUND]
    assert {at for at, h in hits.items() if h} == {88, 94}


@pytest.mark.parametrize("name", ["normal_tower", "handoff_approach_to_tower", "ambiguous_callsigns"])
def test_quiet_scenarios_have_no_hits(name):
    sc = load(name)
    assert [tx.text for tx in sc.transmissions if match_transcript(tx.text)] == []


@pytest.mark.parametrize(
    "text,expected",
    [
        ("May Day, may day, Delta 1123", EventType.EMERGENCY),
        ("PAN-PAN pan-pan, Cessna 123AB", EventType.EMERGENCY),
        ("we had a birdstrike on climb out", EventType.BIRD_STRIKE),
        ("flock of birds went through the left engine", EventType.BIRD_STRIKE),
        ("number one engine, looks like birds", EventType.BIRD_STRIKE),
        ("Delta 1123 stop stop stop", EventType.RUNWAY_INCURSION),
        ("cancel takeoff clearance, I say again cancel takeoff clearance", EventType.RUNWAY_INCURSION),
        ("we have a medical emergency on board", EventType.MEDICAL),
        ("we have a passenger who is unresponsive", EventType.MEDICAL),
        ("request paramedics meet the aircraft", EventType.MEDICAL),
        ("we're going to divert to Oakland", EventType.DIVERSION),
        ("there's a TFR over the stadium", EventType.TFR),
        ("we just got lazed, green laser two miles east", EventType.LASER),
        ("happy birthday to the tower crew tonight", EventType.BANTER),
    ],
)
def test_phrase_rules(text, expected):
    assert expected in types(text)


@pytest.mark.parametrize(
    "text",
    [
        "passenger count one hundred sixty two",  # "passenger" alone is not medical
        "engine start approved",
        "contact ground point eight",
        "expect emergency traffic for two eight right",
        "",
    ],
)
def test_no_false_positives(text):
    assert types(text) == []


def test_hold_position_needs_runway_conflict():
    assert types("Delta 1123 hold position") == []
    assert types("Delta 1123 hold position", lambda: True) == [EventType.RUNWAY_INCURSION]


def test_normalize():
    assert normalize("May-Day!  Take off") == "mayday takeoff"


def test_quote_uses_original_text():
    h = match_transcript("Mayday, mayday, mayday, Delta eleven twenty three, bird strike.")[0]
    assert h.quote.startswith("Mayday")


def test_squawk_7700_fires_once_on_transition():
    sc = load("mayday_bird_strike")
    dal = next(a for a in sc.aircraft if a.callsign == "DAL1123")
    tr = PositionTracker()
    hits = [(p.ts, h) for p in positions(dal) for h in tr.observe(p)]
    squawks = [h for _, h in hits if h.rule.startswith("squawk")]
    assert [h.rule for h in squawks] == ["squawk:7700"]
    assert squawks[0].type is EventType.EMERGENCY
    # A departure climbing from the ground is not a go-around.
    assert not any(h.type is EventType.GO_AROUND for _, h in hits)


def test_duplicate_positions_ignored():
    sc = load("mayday_bird_strike")
    dal = next(a for a in sc.aircraft if a.callsign == "DAL1123")
    tr = PositionTracker()
    ps = positions(dal)
    first = [h for p in ps for h in tr.observe(p)]
    again = [h for p in ps for h in tr.observe(p)]  # redelivery: out of order / duplicate
    assert len(first) == 1 and again == []


def test_go_around_vertical_profile():
    sc = load("go_around")
    swa = next(a for a in sc.aircraft if a.callsign == "SWA1919")
    tr = PositionTracker(elevation_ft=lambda _la, _lo: 13)
    hits = [(p.ts, h) for p in positions(swa) for h in tr.observe(p)]
    ga = [(ts, h) for ts, h in hits if h.rule == "profile:go_around"]
    assert len(ga) == 1
    from _scenarios import T0

    assert T0 + timedelta(seconds=92) < ga[0][0] <= T0 + timedelta(seconds=152)


def test_runway_conflict_and_summary():
    from _scenarios import T0

    from squelch_asr.events.models import PositionMsg

    sc = load("go_around")
    tr = PositionTracker(elevation_ft=lambda _la, _lo: 13)
    for ac in sc.aircraft:
        for p in positions(ac):
            if p.ts <= T0 + timedelta(seconds=90):
                tr.observe(p)
    # In go_around.yaml SWA1919 is still ~3 km out and above 400 ft: no "hold position" conflict.
    assert not tr.runway_conflict(37.6188, -122.3750, T0 + timedelta(seconds=90))
    s = tr.summary("a9e3b2", T0, T0 + timedelta(seconds=90))
    assert "SWA1919" in s and "altitude" in s

    # A departure rolling at 120 kt with another aircraft on the same runway 1 km ahead.
    at = T0 + timedelta(seconds=100)
    tr.observe(PositionMsg("abc123", at, 37.6150, -122.3600, 13, 120.0, on_ground=True, callsign="SKW1"))
    tr.observe(PositionMsg("def456", at, 37.6180, -122.3700, 13, 0.0, on_ground=True, callsign="SKW2"))
    assert tr.runway_conflict(37.6188, -122.3750, at)

from __future__ import annotations

from datetime import UTC, datetime, timedelta

import pytest

from squelch_asr.attribution import (
    AttrContext,
    AttrParams,
    Candidate,
    PreviousTx,
    attribute,
    confusable,
    inherit,
    score_candidate,
)
from squelch_asr.attribution.fuzzy import jaro_winkler, levenshtein
from squelch_asr.attribution.geo import Area, facility_area, haversine_nm
from squelch_asr.attribution.repo import build_candidates

TOWER = AttrContext("tower", runways=("28L",))
T0 = datetime(2026, 12, 9, 16, 0, tzinfo=UTC)


def cand(icao, cs, phase="approach", track=297.0, **kw):
    return Candidate(icao, cs, phase, track, **kw)


def test_jaro_winkler_reference_values() -> None:
    assert jaro_winkler("UAL574", "UAL574") == 1.0
    assert jaro_winkler("UAL574", "UAL547") == pytest.approx(0.9667, abs=1e-3)
    assert jaro_winkler("MARTHA", "MARHTA") == pytest.approx(0.9611, abs=1e-3)
    assert jaro_winkler("", "UAL1") == 0.0
    assert levenshtein("1123", "1124") == 1


def test_score_components() -> None:
    c = cand("a4c2f1", "UAL574")
    assert score_candidate(c, "UAL574", AttrContext("tower")) == pytest.approx(0.75)  # exact + phase
    assert score_candidate(c, "UAL574", TOWER) == pytest.approx(0.90)  # + runway aligned (297 vs 280)
    sq = cand("a4c2f1", "UAL574", squawk_changed_recently=True)
    assert score_candidate(sq, "UAL574", AttrContext("tower", mentions_squawk=True)) == pytest.approx(0.85)
    ground = cand("a4c2f1", "UAL574", phase="ground", track=None)
    assert score_candidate(ground, "UAL574", AttrContext("ground")) == pytest.approx(0.75)
    assert score_candidate(ground, "UAL574", AttrContext("tower")) == pytest.approx(0.60)
    assert score_candidate(ground, "UAL574", AttrContext("tower", runways=("1R",))) == pytest.approx(0.75)
    off_axis = cand("a4c2f1", "UAL574", track=200.0)
    assert score_candidate(off_axis, "UAL574", TOWER) == pytest.approx(0.75)


def test_threshold_and_margin() -> None:
    cands = [cand("a4c2f1", "UAL574"), cand("a9e3b2", "SWA1919")]
    r = attribute(cands, "UAL574", TOWER)
    assert r.icao24 == "a4c2f1" and r.method == "callsign" and r.margin >= 0.2
    assert attribute(cands, "UAL574", TOWER, AttrParams(min_score=0.95)).icao24 is None
    assert attribute(cands, "UAL574", TOWER, AttrParams(min_margin=0.9)).reason == "margin_too_small"


def test_fuzzy_only_never_highlights() -> None:
    r = attribute([cand("a4c2f1", "UAL574")], "UAL575", TOWER)
    assert r.icao24 is None and r.reason == "below_threshold"


def test_duplicate_exact_callsigns_abstain() -> None:
    r = attribute([cand("a4c2f1", "UAL574"), cand("a4c8e3", "UAL574")], "UAL574", TOWER)
    assert r.icao24 is None


def test_similar_callsign_guard() -> None:
    cands = [cand("a4c2f1", "UAL574"), cand("a4c8e3", "UAL547", track=297.0)]
    r = attribute(cands, "UAL574", TOWER)
    assert r.icao24 is None and r.reason.startswith("similar_callsign")
    assert r.margin == pytest.approx(0.90 - (0.4 * jaro_winkler("UAL574", "UAL547") + 0.30), abs=1e-6)
    assert confusable("DAL1123", "DAL1124")
    assert not confusable("UAL574", "SWA1919")
    assert not confusable("UAL574", "UAL574")


def test_blocked_never_chosen() -> None:
    r = attribute([cand("a81c3e", "N617XY")], "N617XY", AttrContext("tower"), blocked=frozenset({"a81c3e"}))
    assert r.icao24 is None and r.reason == "no_candidates"


def test_no_callsign() -> None:
    assert attribute([cand("a4c2f1", "UAL574")], None, TOWER).reason == "no_callsign"


def prev(**kw):
    base = dict(transmission_id="p", end_ts=T0, speaker_role="atc", callsigns=("UAL574",), icao24="a4c2f1",
                score=0.9)
    base.update(kw)
    return PreviousTx(**base)


def test_inherit_rules() -> None:
    cands = [cand("a4c2f1", "UAL574"), cand("a9e3b2", "SWA1919")]
    ok = inherit(prev(), T0 + timedelta(seconds=3), [], cands)
    assert ok.icao24 == "a4c2f1" and ok.method == "inherited"
    assert inherit(prev(), T0 + timedelta(seconds=7), [], cands).icao24 is None  # > 6 s
    assert inherit(prev(speaker_role="pilot"), T0 + timedelta(seconds=1), [], cands).icao24 is None
    assert inherit(prev(callsigns=("UAL574", "SWA1919")), T0 + timedelta(seconds=1), [], cands).icao24 is None
    assert inherit(prev(icao24=None), T0 + timedelta(seconds=1), [], cands).icao24 is None
    assert inherit(None, T0, [], cands).icao24 is None
    # fragments must agree with the inherited callsign
    assert inherit(prev(), T0 + timedelta(seconds=1), [("telephony", "UAL")], cands).icao24 == "a4c2f1"
    assert inherit(prev(), T0 + timedelta(seconds=1), [("telephony", "SWA")], cands).icao24 is None
    assert inherit(prev(), T0 + timedelta(seconds=1), [("digits", "74")], cands).icao24 == "a4c2f1"
    assert inherit(prev(), T0 + timedelta(seconds=1), [("digits", "19")], cands).icao24 is None
    # confusable neighbour -> abstain
    twin = cands + [cand("a4c8e3", "UAL547")]
    assert inherit(prev(), T0 + timedelta(seconds=1), [], twin).icao24 is None


def test_facility_areas() -> None:
    tower = facility_area("tower", {"type": "Point", "coordinates": [-122.379, 37.6213], "radius_nm": 5}, None, None)
    assert tower is not None and tower.radius_nm == 15.0
    assert facility_area("ground", None, 37.6, -122.4).radius_nm == 5.0
    assert facility_area("approach", {"type": "Circle", "center": [-122.379, 37.6213]}, None, None).radius_nm == 60.0
    assert facility_area("atis", None, 37.6, -122.4) is None
    center = facility_area("center", {"type": "Polygon", "coordinates": [[[-125, 35], [-119, 35], [-119, 42],
                                                                           [-125, 42], [-125, 35]]]}, None, None)
    assert center.contains(37.6, -122.4) and not center.contains(45.0, -122.4)
    assert facility_area("center", None, 37.6, -122.4) is None
    assert center.bbox() == (35, 42, -125, -119)
    assert haversine_nm(37.6213, -122.379, 37.6213 + 1 / 60, -122.379) == pytest.approx(1.0, abs=0.01)


def test_build_candidates_window_and_squawk() -> None:
    area = Area(37.6213, -122.379, 15.0)
    rows = [
        ("a4c2f1", T0 - timedelta(seconds=30), 37.60, -122.33, 297.0, "4521", "UAL574", "approach", False),
        ("a4c2f1", T0 + timedelta(seconds=1), 37.61, -122.35, 297.0, "7700", "UAL574", "approach", False),
        ("a9e3b2", T0 - timedelta(seconds=20), 37.55, -122.21, 297.0, "4610", "SWA1919", "approach", False),  # stale
        ("abcdef", T0, 38.50, -122.0, 0.0, None, "FAR1", "cruise", False),  # outside 15 nm
        ("a81c3e", T0, 37.60, -122.33, 90.0, "1200", "N617XY", "cruise", False),  # blocked
    ]
    out = build_candidates(rows, area, T0, T0 + timedelta(seconds=3), frozenset({"a81c3e"}))
    assert [c.icao24 for c in out] == ["a4c2f1"]
    assert out[0].squawk_changed_recently and out[0].callsign == "UAL574"

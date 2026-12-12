"""Simulator scenarios through the full Processor (fake engine = scenario text, positions = tracks)."""

from __future__ import annotations

import pytest

from squelch_asr.common import topics

from . import harness


def scenario(scenarios, name):
    for sc in scenarios:
        if sc["_name"] == name:
            return sc
    pytest.skip(f"scenario {name} missing")


def run_scenario(scenarios, extractor, name, **kw):
    sc = scenario(scenarios, name)
    deps, repo, store, pub, jobs, clock = harness.build(sc, **kw)
    deps.extractor = extractor
    harness.run(deps, repo, jobs, clock)
    icao_by_callsign = {a.get("callsign"): a["icao24"] for a in sc.get("aircraft", [])}
    return sc, store, pub, jobs, icao_by_callsign


def final_attr(store, rec):
    return store.attributions[(rec.job.transmission_id, "attr-2026.12/final")]


def test_ambiguous_callsigns_never_highlight(scenarios, extractor) -> None:
    """Acceptance B4 / WP8: two aircraft with similar callsigns -> icao24 null, no highlight, ever."""
    _, store, pub, jobs, _ = run_scenario(scenarios, extractor, "ambiguous_callsigns")
    assert jobs
    for rec in jobs:
        for mv in ("attr-2026.12/stream", "attr-2026.12/final"):
            assert store.attributions[(rec.job.transmission_id, mv)].icao24 is None, rec.job.transmission_id
    attrs = pub.on(topics.ATTRIBUTIONS)
    assert len(attrs) == 2 * len(jobs)
    assert all(m.value["icao24"] is None for m in attrs)


def test_normal_tower_highlights_are_never_wrong(scenarios, extractor) -> None:
    _, store, pub, jobs, by_cs = run_scenario(scenarios, extractor, "normal_tower")
    highlighted = 0
    for rec in jobs:
        a = final_attr(store, rec)
        if a.icao24 is not None:
            highlighted += 1
            assert a.icao24 == by_cs[rec.truth_callsign], (rec.truth_callsign, a)
    # most transmissions name an aircraft on the map: the majority should highlight
    assert highlighted >= len(jobs) * 0.7, highlighted
    # the LADD-blocked Cessna never appears
    assert all(m.value["icao24"] != "a81c3e" for m in pub.on(topics.ATTRIBUTIONS))


def test_normal_tower_roles_and_callsigns(scenarios, extractor) -> None:
    _, store, pub, jobs, _ = run_scenario(scenarios, extractor, "normal_tower")
    finals = {m.value["transmission_id"]: m.value for m in pub.on(topics.TRANSCRIPTS)}
    correct_role = sum(finals[r.job.transmission_id]["speaker_role"] == r.truth_speaker for r in jobs)
    assert correct_role == len(jobs)
    for r in jobs:
        assert r.truth_callsign in finals[r.job.transmission_id]["callsigns"]
        assert finals[r.job.transmission_id]["rank"] == 1


def test_captions_partial_before_final_and_trace_ids(scenarios, extractor) -> None:
    _, store, pub, jobs, _ = run_scenario(scenarios, extractor, "normal_tower")
    first = jobs[0].job.transmission_id
    seq = [m.topic for m in pub.messages if m.value.get("transmission_id") == first]
    assert seq[0] == topics.TRANSCRIPTS_PARTIAL
    assert seq.index(topics.TRANSCRIPTS) > seq.index(topics.TRANSCRIPTS_PARTIAL)
    assert all(m.trace_id == "trace-0" for m in pub.messages if m.value.get("transmission_id") == first)
    partial = pub.on(topics.TRANSCRIPTS_PARTIAL)[0].value
    assert partial["model_version"] == "asr-stream-2026.12"
    assert "delayed" not in partial
    # stream (rank 0) and final (rank 1) transcripts are both stored
    assert store.transcripts[(first, "asr-stream-2026.12")].model_rank == 0
    assert store.transcripts[(first, "asr-final-2026.12")].model_rank == 1


def test_blocked_aircraft_never_attributed(scenarios, extractor) -> None:
    _, store, pub, jobs, by_cs = run_scenario(scenarios, extractor, "normal_tower",
                                              blocked=frozenset({"a4c2f1"}))  # UAL574
    for rec in jobs:
        assert final_attr(store, rec).icao24 != "a4c2f1"


def test_thresholds_come_from_flags(scenarios, extractor) -> None:
    _, store, _, jobs, _ = run_scenario(scenarios, extractor, "normal_tower", flags={"attr_min": 0.99})
    assert all(final_attr(store, r).icao24 is None for r in jobs)


@pytest.mark.parametrize("name", ["go_around", "mayday_bird_strike", "stuck_squelch", "receiver_drop"])
def test_other_tower_scenarios_never_wrong(scenarios, extractor, name) -> None:
    sc = scenario(scenarios, name)
    if any(f.get("label", "").lower().find("tower") < 0 for f in sc.get("feeds", [])[:1]):
        pytest.skip("not a tower feed scenario")
    _, store, _, jobs, by_cs = run_scenario(scenarios, extractor, name)
    for rec in jobs:
        a = final_attr(store, rec)
        if a.icao24 is not None and rec.truth_callsign in by_cs:
            assert a.icao24 == by_cs[rec.truth_callsign]

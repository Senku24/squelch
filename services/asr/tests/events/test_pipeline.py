from datetime import timedelta

import pytest
from _event_fakes import FakeMetrics, FakeStore, Recorder, TransitionError
from _scenarios import T0, load, positions, tx_id

from squelch_asr.events.config import Settings
from squelch_asr.events.context import TranscriptCache
from squelch_asr.events.llm import LLMError
from squelch_asr.events.models import AttributionMsg, Classification, EventType, Severity, TranscriptMsg
from squelch_asr.events.pipeline import Classifier, Detector, should_autopublish
from squelch_asr.events.rules import PositionTracker
from squelch_asr.events.store import Airport

KSFO = Airport("KSFO", 37.6188, -122.3750, 13)


def setup(scenario: str, attribute_pilots: bool = True):
    sc = load(scenario)
    store = FakeStore()
    store.add_airport(KSFO)
    for label, fid in sc.feeds.items():
        store.feeds[fid] = (label, "KSFO")
    icao_by_cs = {a.callsign: a.icao24 for a in sc.aircraft}
    signals = []
    for tx in sc.transmissions:
        fid = sc.feeds[tx.feed]
        start = T0 + timedelta(seconds=tx.at)
        tid = tx_id(fid, start)
        store.add_transmission(tid, fid, start)
        if attribute_pilots and tx.speaker == "pilot":
            store.attributions[tid] = icao_by_cs.get(tx.callsign)
        msg = TranscriptMsg(tid, fid, tx.text, tx.speaker, (tx.callsign,), 0.95, "asr-final", 1)
        signals.append((start, "tx", msg))
    for ac in sc.aircraft:
        for p in positions(ac):
            signals.append((p.ts, "pos", p))
    signals.sort(key=lambda s: (s[0], s[1]))
    return sc, store, signals


def make(store, settings=None, llm=None, clock_s=900):
    s = settings or Settings()
    m = FakeMetrics()
    rec = Recorder()
    cache = TranscriptCache()
    tracker = PositionTracker(elevation_ft=lambda _a, _b: 13)
    det = Detector(store, rec, s, m, tracker, cache)
    cls = Classifier(
        store, s, m, llm, tracker, cache, clock=lambda: T0 + timedelta(seconds=clock_s), sleep=lambda _x: None
    )
    return det, cls, rec, m


def run(det, signals):
    for _ts, kind, obj in signals:
        if kind == "tx":
            det.on_transcript(obj)
        else:
            det.on_position(obj)


def candidates(rec):
    return [v for t, _k, v in rec.sent if t == "events.candidate"]


def test_mayday_bird_strike_one_event_awaiting_review_then_published_once():
    _sc, store, signals = setup("mayday_bird_strike")
    det, cls, rec, m = make(store)
    run(det, signals)

    assert len(store.events) == 1
    ev = next(iter(store.events.values()))
    assert ev.type is EventType.EMERGENCY and ev.severity is Severity.HIGH
    assert ev.icao24 == "a37b8e" and ev.callsign == "DAL1123" and ev.airport_icao == "KSFO"
    assert {"phrase:mayday", "phrase:bird_strike", "squawk:7700"} <= set(ev.rules)
    assert len(store.links[ev.id]) == 2  # the Mayday call and "roger mayday"
    assert ev.replay_from < T0 + timedelta(seconds=88) < ev.replay_to
    (msg,) = candidates(rec)
    assert msg["dedupe_key"] == ev.dedupe_key and msg["type"] == "emergency" and msg["severity"] == "high"
    assert m.candidates.get(type="emergency") == 1

    assert cls.handle(ev.dedupe_key) == "awaiting_review"
    ev = store.events[ev.id]
    assert ev.status == "candidate" and ev.review_requested_at is not None
    assert "bird strike" in ev.title.lower() and len(ev.title) <= 70 and "!" not in ev.title
    assert store.outbox == []  # high severity never auto-publishes
    assert cls.handle(ev.dedupe_key) == "skip"  # redelivered candidate message

    # Replay the whole scenario, on the same detector and on a restarted one: no duplicates.
    run(det, signals)
    det2, _cls2, rec2, _m2 = make(store)
    run(det2, signals)
    assert len(store.events) == 1 and len(candidates(rec)) == 1 and candidates(rec2) == []

    # Acceptance C4: exactly one published event, after the reviewer approves it.
    payload = store.review_approve(ev.id)
    assert payload["status"] == "published" and payload["type"] == "emergency"
    assert len([o for o in store.outbox if o[0] == "events.confirmed"]) == 1


def test_go_around_published_without_review():
    _sc, store, signals = setup("go_around")
    det, cls, rec, m = make(store)
    run(det, signals)
    assert len(store.events) == 1
    ev = next(iter(store.events.values()))
    assert ev.type is EventType.GO_AROUND and ev.severity is Severity.MEDIUM
    assert "profile:go_around" in ev.rules and "phrase:go_around" in ev.rules
    assert len(candidates(rec)) == 1

    assert cls.handle(ev.dedupe_key) == "published"
    (topic, key, payload) = store.outbox[0]
    assert topic == "events.confirmed" and key == ev.id
    assert payload["status"] == "published" and payload["severity"] == "medium"
    assert payload["airport_icao"] == "KSFO" and payload["replay_from"] < payload["replay_to"]
    assert "SWA 1919" in payload["title"]
    assert m.published.get(type="go_around") == 1
    assert cls.handle(ev.dedupe_key) == "skip"
    assert len(store.outbox) == 1


@pytest.mark.parametrize("flag,expected", [("none", "confirmed"), ("low", "confirmed"), ("medium", "published")])
def test_autopublish_flag(flag, expected):
    _sc, store, signals = setup("go_around")
    store.flag = flag
    det, cls, _rec, _m = make(store)
    run(det, signals)
    ev = next(iter(store.events.values()))
    assert cls.handle(ev.dedupe_key) == expected
    assert (len(store.outbox) == 1) is (expected == "published")


def test_should_autopublish():
    assert should_autopublish(Severity.LOW, "low")
    assert should_autopublish(Severity.MEDIUM, "medium")
    assert not should_autopublish(Severity.MEDIUM, "low")
    assert not should_autopublish(Severity.HIGH, "medium")
    assert not should_autopublish(Severity.LOW, "none")
    assert not should_autopublish(Severity.LOW, "bogus")  # unknown flag fails safe


def _one_event(store, signals, det):
    run(det, signals)
    return next(iter(store.events.values()))


def test_forward_only_transitions():
    _sc, store, signals = setup("go_around")
    det, cls, _rec, _m = make(store)
    ev = _one_event(store, signals, det)
    c = Classification(True, 0.9, "t", "s", None, "rules")
    assert store.confirm(ev.id, c, publish=False) is True
    assert store.confirm(ev.id, c, publish=True) is None  # no longer an unclassified candidate
    assert store.reject(ev.id, c) is False
    assert store.request_review(ev.id, c) is False
    with pytest.raises(TransitionError):
        store._status(store.events[ev.id], "candidate")
    assert cls.handle(ev.dedupe_key) == "skip"


def test_high_severity_cannot_be_confirmed_without_reviewer():
    _sc, store, signals = setup("mayday_bird_strike")
    det, _cls, _rec, _m = make(store)
    ev = _one_event(store, signals, det)
    assert store.confirm(ev.id, Classification(True, 0.9, "t", "s", None, "rules"), publish=True) is None
    with pytest.raises(TransitionError):
        store._status(store.events[ev.id], "confirmed")


class FailingLLM:
    name = "llm:test"

    def classify(self, ctx):
        raise LLMError("boom", "timeout")


def test_llm_failure_retries_then_falls_back_to_rules():
    _sc, store, signals = setup("go_around")
    det, cls, _rec, _m = make(store, llm=FailingLLM())
    ev = _one_event(store, signals, det)
    assert cls.handle(ev.dedupe_key) == "retry"
    assert cls.handle(ev.dedupe_key, wait=False) == "retry"
    assert cls.handle(ev.dedupe_key, wait=False) == "published"  # third attempt: rules
    assert store.events[ev.id].classify_attempts == 3


class RejectingLLM:
    name = "llm:test"

    def classify(self, ctx):
        assert any("going around" in ln.text.lower() for ln in ctx.transcript)
        assert ctx.positions_summary and "SWA1919" in ctx.positions_summary
        return Classification(False, 0.2, "x", "y", None, "llm:test", reason="training call")


def test_llm_rejection_and_context():
    _sc, store, signals = setup("go_around")
    det, cls, _rec, m = make(store, llm=RejectingLLM())
    ev = _one_event(store, signals, det)
    assert cls.handle(ev.dedupe_key) == "rejected"
    assert store.events[ev.id].status == "rejected"
    assert m.rejected.get(type="go_around") == 1 and store.outbox == []


def test_sweeper_classifies_lost_candidates():
    _sc, store, signals = setup("go_around")
    s = Settings(sweep_after=timedelta(seconds=0))
    det, cls, _rec, _m = make(store, settings=s)
    ev = _one_event(store, signals, det)
    assert cls.sweep() == 1
    assert store.events[ev.id].status == "published"
    assert cls.sweep() == 0


def test_blocked_aircraft_dropped():
    _sc, store, signals = setup("mayday_bird_strike")
    store.blocked_icao.add("a37b8e")
    store.blocked_reg.add("DAL1123")
    det, _cls, rec, _m = make(store)
    run(det, signals)
    assert store.events == {} and candidates(rec) == []


def test_late_attribution_fills_aircraft():
    _sc, store, signals = setup("mayday_bird_strike", attribute_pilots=False)
    det, _cls, _rec, _m = make(store)
    txs = [s for s in signals if s[1] == "tx"]
    run(det, txs)
    ev = next(iter(store.events.values()))
    assert ev.icao24 is None and ev.callsign == "DAL1123"
    mayday_tid = next(o.transmission_id for _t, _k, o in txs if "Mayday" in o.text)
    det.on_attribution(AttributionMsg(mayday_tid, ev.feed_id, "a37b8e", 0.9, 0.3, "attr"))
    assert store.events[ev.id].icao24 == "a37b8e"
    det.on_attribution(AttributionMsg(mayday_tid, ev.feed_id, None, 0.2, None, "attr"))  # unsure: no change
    assert store.events[ev.id].icao24 == "a37b8e"


def test_banter_rejected_without_llm_and_rate_limited():
    store = FakeStore()
    fid = "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b"
    store.feeds[fid] = ("SFO Tower", "KSFO")
    det, cls, rec, _m = make(store)
    for i, at in enumerate((0, 60, 900)):
        start = T0 + timedelta(seconds=at)
        tid = tx_id(fid, start)
        store.add_transmission(tid, fid, start)
        det.on_transcript(TranscriptMsg(tid, fid, f"merry christmas tower {i}", "pilot", (), 0.9, "m", 1))
    assert len(candidates(rec)) == 2  # second one inside the 10 min cooldown
    for ev in list(store.events.values()):
        assert cls.handle(ev.dedupe_key, wait=False) == "rejected"

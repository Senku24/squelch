from __future__ import annotations

import json
import logging
from types import SimpleNamespace

import pytest

from squelch_asr.common import topics
from squelch_asr.common.config import ConfigError, Env, split_addr
from squelch_asr.common.fakes import FakePublisher
from squelch_asr.common.flags import Flags
from squelch_asr.common.kafka import OffsetTracker
from squelch_asr.common.logging import JsonFormatter, log_context
from squelch_asr.common.s3 import parse_uri
from squelch_asr.common.timeutil import fmt_ts, parse_ts
from squelch_asr.scheduler import NewestFirstQueue


def test_env_parsing() -> None:
    e = Env({"A": "5", "B": "1.5", "C": "yes", "D": "500ms", "E": "8h", "F": " a, b ,", "G": ""})
    assert e.int("A", 0) == 5 and e.float("B", 0) == 1.5 and e.bool("C", False)
    assert e.duration("D", 0) == 0.5 and e.duration("E", 0) == 28800
    assert e.list("F") == ["a", "b"] and e.str("G", "dflt") == "dflt"
    with pytest.raises(ConfigError):
        Env({"X": "nope"}).int("X", 1)
    with pytest.raises(ConfigError):
        Env({}).str("REQ", required=True)
    with pytest.raises(ConfigError):
        Env({"X": "2"}).float("X", 0, max_value=1)
    assert split_addr(":9115") == ("0.0.0.0", 9115)
    assert split_addr("127.0.0.1:9115") == ("127.0.0.1", 9115)


def test_asr_config_from_env() -> None:
    from squelch_asr.worker import AsrConfig

    cfg = AsrConfig.from_env(Env({"DATABASE_URL": "postgres://x", "KAFKA_BROKERS": "k:9092", "ASR_ENGINE": "fake",
                                  "ATTR_MIN": "0.8", "ASR_DELAYED_AFTER": "15s"}))
    assert cfg.engine == "fake" and cfg.common.ops_addr == ":9115" and cfg.group == "asr"
    assert cfg.pipeline.attr_min_default == 0.8 and cfg.pipeline.delayed_after_s == 15
    assert cfg.stream_beam == 1 and cfg.model_streaming == "small.en"
    with pytest.raises(ConfigError):
        AsrConfig.from_env(Env({"DATABASE_URL": "x", "KAFKA_BROKERS": "y", "ASR_ENGINE": "nemo"}))


def test_offset_tracker_out_of_order() -> None:
    t = OffsetTracker()
    tp = ("transmissions.closed", 3)
    for o in (10, 11, 12, 13):
        t.add(tp, o)
    t.done(tp, 12)  # newest-first: later offsets finish first
    t.done(tp, 13)
    assert t.committable() == {}
    t.done(tp, 10)
    assert t.committable() == {tp: 11}
    t.done(tp, 11)
    assert t.committable() == {tp: 14}
    assert t.committable() == {}
    t.add(tp, 14)
    t.revoke([tp])
    t.done(tp, 14)  # ignored after revoke
    assert t.committable() == {} and t.in_flight() == 0


def test_topic_validation() -> None:
    ok = json.loads(open(_example("transmissions.closed")).read())
    topics.validate(topics.TRANSMISSIONS_CLOSED, ok)
    for name in ("transcripts", "transcripts.partial", "attributions"):
        topics.validate(name, json.loads(open(_example(name)).read()))
    with pytest.raises(topics.PayloadError):
        topics.validate(topics.ATTRIBUTIONS, {**json.loads(open(_example("attributions")).read()), "icao24": "XYZ"})
    with pytest.raises(topics.PayloadError):
        topics.validate(topics.TRANSMISSIONS_CLOSED, {**ok, "schema_version": 2})
    with pytest.raises(topics.PayloadError):
        topics.validate(topics.TRANSCRIPTS_PARTIAL, {"schema_version": 1})


def _example(name: str) -> str:
    from pathlib import Path

    return str(Path(__file__).resolve().parents[3] / "contracts" / "examples" / "topics" / f"{name}.json")


def test_fake_publisher_validates() -> None:
    p = FakePublisher()
    with pytest.raises(topics.PayloadError):
        p.publish(topics.ATTRIBUTIONS, "k", {"schema_version": 1})


def test_flags_ttl_and_fallback() -> None:
    calls = {"n": 0}
    now = {"t": 0.0}

    def loader():
        calls["n"] += 1
        if calls["n"] == 2:
            raise ConnectionError("db down")
        return {"attr_min": 0.8 if calls["n"] == 1 else 0.7}

    f = Flags(loader, ttl_s=30, clock=lambda: now["t"])
    assert f.number("attr_min", 0.75) == 0.8
    now["t"] = 10
    assert f.number("attr_min", 0.75) == 0.8 and calls["n"] == 1  # cached
    now["t"] = 40
    assert f.number("attr_min", 0.75) == 0.8  # reload failed: keep last
    now["t"] = 80
    assert f.number("attr_min", 0.75) == 0.7
    assert Flags(None).number("x", 1.5) == 1.5


def test_json_logs_carry_context() -> None:
    rec = logging.LogRecord("t", logging.INFO, "f", 1, "hello", None, None)
    rec.latency_ms = 42
    with log_context(trace_id="tr", feed_id="fd", transmission_id="tx"):
        out = json.loads(JsonFormatter("asr").format(rec))
    assert out["component"] == "asr" and out["trace_id"] == "tr" and out["feed_id"] == "fd"
    assert out["transmission_id"] == "tx" and out["latency_ms"] == 42 and out["msg"] == "hello"


def test_misc_helpers() -> None:
    assert parse_uri("s3://bucket/audio/a/b.ogg") == ("bucket", "audio/a/b.ogg")
    with pytest.raises(ValueError):
        parse_uri("https://x/y")
    ts = parse_ts("2026-12-09T16:34:12.120Z")
    assert fmt_ts(ts) == "2026-12-09T16:34:12.120Z"


def test_newest_first_queue() -> None:
    q: NewestFirstQueue = NewestFirstQueue("t")
    mk = lambda e, src="live", tp=("t", 0): SimpleNamespace(end_epoch=e, source=src, msg=SimpleNamespace(tp=tp))  # noqa: E731
    q.push(mk(10))
    q.push(mk(30, "backfill"))
    q.push(mk(20))
    q.push(mk(15, tp=("t", 1)))
    assert [q.pop(0).end_epoch for _ in range(1)] == [20]
    dropped = q.drop([("t", 1)])
    assert [d.end_epoch for d in dropped] == [15]
    assert q.pop(0).end_epoch == 10
    assert q.pop(0).end_epoch == 30  # backfill last
    assert q.pop(0.01) is None

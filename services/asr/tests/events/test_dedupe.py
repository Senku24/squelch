from datetime import UTC, datetime, timedelta

from squelch_asr.events.dedupe import OpenEvent, bucket_start, choose_merge_target, dedupe_key
from squelch_asr.events.models import EventType

T = datetime(2026, 12, 9, 16, 34, 12, 120000, tzinfo=UTC)
W = timedelta(minutes=15)


def ev(id_, type_, at, icao=None, cs=None, feed="f1", status="candidate"):
    return OpenEvent(id_, type_, status, icao, cs, feed, at)


def test_key_format_and_bucket():
    assert bucket_start(T) == datetime(2026, 12, 9, 16, 34, tzinfo=UTC)
    assert dedupe_key(EventType.BIRD_STRIKE, "a4c2f1", T) == "bird_strike:a4c2f1:2026-12-09T16:34:00Z"
    # Same bucket, same key: replays land on the same row.
    assert dedupe_key(EventType.EMERGENCY, "x", T) == dedupe_key(EventType.EMERGENCY, "x", T + timedelta(seconds=30))
    # Bucket edge: different keys, which is why the sliding merge exists.
    assert dedupe_key(EventType.EMERGENCY, "x", T) != dedupe_key(EventType.EMERGENCY, "x", T + timedelta(seconds=110))


def pick(rows, t, at, icao=None, cs=None, feed="f1"):
    return choose_merge_target(rows, event_type=t, icao24=icao, callsign=cs, feed_id=feed, at=at, incident_window=W)


def test_same_type_same_feed_within_120s_merges_across_bucket_edge():
    rows = [ev("e1", EventType.GO_AROUND, T, cs="SWA1919")]
    assert pick(rows, EventType.GO_AROUND, T + timedelta(seconds=110), cs="SWA1919").id == "e1"
    assert pick(rows, EventType.GO_AROUND, T + timedelta(seconds=110)).id == "e1"  # no callsign heard
    assert pick(rows, EventType.GO_AROUND, T + timedelta(seconds=121), cs="SWA1919") is None


def test_incident_family_merges_within_window():
    rows = [ev("e1", EventType.EMERGENCY, T, cs="DAL1123")]
    # The 7700 squawk (positions: icao + callsign, no feed) joins the Mayday event.
    assert pick(rows, EventType.EMERGENCY, T + timedelta(seconds=8), icao="a37b8e", cs="DAL1123", feed=None).id == "e1"
    assert pick(rows, EventType.BIRD_STRIKE, T + timedelta(minutes=10), cs="DAL1123").id == "e1"
    assert pick(rows, EventType.DIVERSION, T + timedelta(minutes=16), cs="DAL1123") is None


def test_different_aircraft_never_merge():
    rows = [ev("e1", EventType.EMERGENCY, T, icao="a37b8e", cs="DAL1123")]
    assert pick(rows, EventType.EMERGENCY, T, icao="a4c2f1", cs="UAL574") is None
    assert pick(rows, EventType.EMERGENCY, T, cs="UAL574") is None


def test_unrelated_types_do_not_merge_and_rejected_is_closed():
    rows = [ev("e1", EventType.GO_AROUND, T, cs="SWA1919")]
    assert pick(rows, EventType.LASER, T, cs="SWA1919") is None
    rows = [ev("e1", EventType.EMERGENCY, T, cs="DAL1123", status="rejected")]
    assert pick(rows, EventType.EMERGENCY, T, cs="DAL1123") is None

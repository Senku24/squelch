"""In-memory stand-ins for the database, producer and metrics.

`FakeStore` mirrors `PostgresEventStore` semantics that matter for correctness: the UNIQUE
dedupe_key, the forward-only status trigger, the high-severity reviewer CHECK, conditional
transitions, and the outbox row written with publish.
"""

from __future__ import annotations

from dataclasses import replace
from datetime import UTC, datetime, timedelta
from typing import Any

from squelch_asr.events.classifier import WindowLine
from squelch_asr.events.dedupe import OpenEvent, choose_merge_target, dedupe_key, outranks
from squelch_asr.events.models import Candidate, Classification, Severity
from squelch_asr.events.store import Airport, EventRow, UpsertResult, new_id, replay_bounds
from squelch_asr.events.text import iso

FORWARD = {("candidate", "confirmed"), ("candidate", "rejected"), ("confirmed", "published"), ("confirmed", "rejected")}


class TransitionError(Exception):
    pass


class FakeMetric:
    def __init__(self) -> None:
        self.counts: dict[tuple[tuple[str, str], ...], float] = {}
        self._labels: tuple[tuple[str, str], ...] = ()
        self.observed: list[float] = []

    def labels(self, **kw: str) -> FakeMetric:
        m = FakeMetric.__new__(FakeMetric)
        m.counts = self.counts
        m.observed = self.observed
        m._labels = tuple(sorted(kw.items()))
        return m

    def inc(self, n: float = 1) -> None:
        self.counts[self._labels] = self.counts.get(self._labels, 0) + n

    def set(self, v: float) -> None:
        self.counts[self._labels] = v

    def observe(self, v: float) -> None:
        self.observed.append(v)

    def get(self, **kw: str) -> float:
        return self.counts.get(tuple(sorted(kw.items())), 0)


class FakeMetrics:
    def __init__(self) -> None:
        for n in ("candidates", "confirmed", "rejected", "published", "llm_calls", "llm_latency", "lag", "messages"):
            setattr(self, n, FakeMetric())


class Recorder:
    def __init__(self) -> None:
        self.sent: list[tuple[str, str, dict[str, Any]]] = []

    def __call__(self, topic: str, key: str, value: dict[str, Any], trace_id: str | None) -> None:
        self.sent.append((topic, key, value))


class FakeStore:
    def __init__(self) -> None:
        self.events: dict[str, EventRow] = {}
        self.published_at: dict[str, datetime] = {}
        self.reviewed_by: dict[str, str] = {}
        self.links: dict[str, set[str]] = {}
        self.transmissions: dict[str, tuple[datetime, datetime | None, str]] = {}
        self.transcripts: dict[str, WindowLine] = {}
        self.attributions: dict[str, str | None] = {}
        self.blocked_icao: set[str] = set()
        self.blocked_reg: set[str] = set()
        self.feeds: dict[str, tuple[str, str | None]] = {}
        self._airports: list[Airport] = []
        self.flag = "medium"
        self.outbox: list[tuple[str, str, dict[str, Any]]] = []

    # --- helpers for tests ---

    def add_transmission(self, tid: str, feed: str, start: datetime, end: datetime | None = None) -> None:
        self.transmissions[tid] = (start, end or start + timedelta(seconds=4), feed)

    def add_airport(self, a: Airport) -> None:
        self._airports.append(a)

    def _status(self, row: EventRow, new: str) -> None:
        if row.status == new:
            return
        if (row.status, new) not in FORWARD:
            raise TransitionError(f"{row.status} -> {new}")
        if row.severity is Severity.HIGH and new in ("confirmed", "published") and row.id not in self.reviewed_by:
            raise TransitionError("high severity needs reviewed_by")
        row.status = new

    def review_approve(self, event_id: str, reviewer: str = "rev-1") -> dict[str, Any]:
        """What the API's approve endpoint does (candidate -> confirmed -> published + outbox)."""
        row = self.events[event_id]
        self.reviewed_by[event_id] = reviewer
        self._status(row, "confirmed")
        self._status(row, "published")
        self.published_at[event_id] = datetime.now(UTC)
        p = self.payload(event_id)
        self.outbox.append(("events.confirmed", event_id, p))
        return p

    def payload(self, event_id: str) -> dict[str, Any]:
        r = self.events[event_id]
        d = {
            "id": r.id,
            "type": r.type.value,
            "severity": r.severity.value,
            "status": r.status,
            "title": r.title,
            "summary": r.summary,
            "quote": r.quote,
            "airport_icao": r.airport_icao,
            "feed_id": r.feed_id,
            "icao24": r.icao24,
            "detected_at": iso(r.detected_at),
            "published_at": iso(self.published_at.get(event_id)),
            "view_count": 0,
            "replay_from": iso(r.replay_from),
            "replay_to": iso(r.replay_to),
        }
        return {k: v for k, v in d.items() if v is not None}

    # --- EventStore ---

    def upsert_candidate(
        self, c: Candidate, incident_window: timedelta, replay_pad: timedelta, replay_max: timedelta
    ) -> UpsertResult | None:
        feed_id = c.feed_id if c.feed_id in self.feeds else None
        airport = self.feeds[feed_id][1] if feed_id else None
        sig = c.signal_to or c.detected_at
        rows = [
            OpenEvent(r.id, r.type, r.status, r.icao24, r.callsign, r.feed_id, r.last_signal_at)
            for r in self.events.values()
            if r.last_signal_at is not None and abs(r.last_signal_at - c.detected_at) <= incident_window
        ]
        t = choose_merge_target(
            rows,
            event_type=c.type,
            icao24=c.icao24,
            callsign=c.callsign,
            feed_id=feed_id,
            at=c.detected_at,
            incident_window=incident_window,
        )
        if t is not None:
            r = self.events[t.id]
            r.last_signal_at = max(r.last_signal_at, sig)
            r.rules = sorted(set(r.rules) | set(c.rules))
            r.rule_confidence = max(r.rule_confidence, c.confidence)
            r.callsign = r.callsign or c.callsign
            if r.status != "published":
                r.icao24 = r.icao24 or c.icao24
            r.feed_id = r.feed_id or feed_id
            r.airport_icao = r.airport_icao or airport
            r.quote = r.quote or c.quote
            r.replay_from, r.replay_to = replay_bounds(
                r.replay_from, r.replay_to, c.signal_from, c.signal_to, replay_pad, replay_max
            )
            if r.status == "candidate" and r.classified_at is None and outranks(c.type, r.type):
                r.type = c.type
                if c.severity.rank > r.severity.rank:
                    r.severity = c.severity
            self._link(r.id, c.transmission_ids)
            return UpsertResult(r.id, r.dedupe_key, False, r.status)
        key = dedupe_key(c.type, c.subject, c.detected_at)
        for r in self.events.values():
            if r.dedupe_key == key:  # UNIQUE conflict -> DO NOTHING
                self._link(r.id, c.transmission_ids)
                return UpsertResult(r.id, key, False, r.status)
        f, to = replay_bounds(
            None, None, c.signal_from or c.detected_at, c.signal_to or c.detected_at, replay_pad, replay_max
        )
        row = EventRow(
            id=new_id(),
            type=c.type,
            severity=c.severity,
            status="candidate",
            dedupe_key=key,
            detected_at=c.detected_at,
            icao24=c.icao24,
            callsign=c.callsign,
            feed_id=feed_id,
            airport_icao=airport,
            rules=list(c.rules),
            rule_confidence=c.confidence,
            quote=c.quote,
            replay_from=f,
            replay_to=to,
            last_signal_at=sig,
        )
        self.events[row.id] = row
        self._link(row.id, c.transmission_ids)
        return UpsertResult(row.id, key, True, "candidate")

    def _link(self, eid: str, tids: list[str]) -> None:
        s = self.links.setdefault(eid, set())
        s.update(t for t in tids if t in self.transmissions)

    def load(self, *, dedupe_key: str | None = None, event_id: str | None = None) -> EventRow | None:
        for r in self.events.values():
            if (event_id and r.id == event_id) or (dedupe_key and r.dedupe_key == dedupe_key):
                out = replace(r)
                out.transmission_ids = sorted(self.links.get(r.id, ()), key=lambda t: self.transmissions[t][0])
                return out
        return None

    def record_attempt(self, event_id: str) -> int:
        r = self.events[event_id]
        r.classify_attempts += 1
        return r.classify_attempts

    def _text(self, r: EventRow, c: Classification) -> None:
        r.title, r.summary = c.title, c.summary
        r.quote = c.quote or r.quote
        r.classified_at = datetime.now(UTC)

    def reject(self, event_id: str, c: Classification) -> bool:
        r = self.events[event_id]
        if r.status != "candidate" or r.classified_at is not None:
            return False
        self._status(r, "rejected")
        self._text(r, c)
        return True

    def request_review(self, event_id: str, c: Classification) -> bool:
        r = self.events[event_id]
        if r.status != "candidate" or r.classified_at is not None:
            return False
        self._text(r, c)
        r.review_requested_at = datetime.now(UTC)
        return True

    def confirm(self, event_id: str, c: Classification, publish: bool) -> dict[str, Any] | None | bool:
        r = self.events[event_id]
        if r.status != "candidate" or r.classified_at is not None or r.severity is Severity.HIGH:
            return None
        self._status(r, "confirmed")
        self._text(r, c)
        if not publish:
            return True
        self._status(r, "published")
        self.published_at[event_id] = datetime.now(UTC)
        p = self.payload(event_id)
        self.outbox.append(("events.confirmed", event_id, p))
        return p

    def autopublish_max(self) -> str:
        return self.flag

    def window(self, feed_ids: list[str], start: datetime, end: datetime) -> list[WindowLine]:
        return sorted(
            (
                ln
                for tid, ln in self.transcripts.items()
                if self.transmissions[tid][2] in feed_ids and start <= ln.start_ts <= end
            ),
            key=lambda ln: ln.start_ts,
        )

    def transmission_times(self, ids: list[str]) -> dict[str, tuple[datetime, datetime | None, str]]:
        return {i: self.transmissions[i] for i in ids if i in self.transmissions}

    def feed_info(self, feed_id: str) -> tuple[str, str | None] | None:
        return self.feeds.get(feed_id)

    def airports(self) -> list[Airport]:
        return self._airports

    def attribution_for(self, transmission_id: str) -> str | None:
        return self.attributions.get(transmission_id)

    def fill_icao(self, transmission_id: str, icao24: str) -> int:
        n = 0
        for eid, tids in self.links.items():
            r = self.events[eid]
            if transmission_id in tids and r.icao24 is None and r.status in ("candidate", "confirmed"):
                r.icao24 = icao24
                n += 1
        return n

    def is_blocked(self, icao24: str | None, callsign: str | None) -> bool:
        return bool((icao24 and icao24 in self.blocked_icao) or (callsign and callsign in self.blocked_reg))

    def position_summary(self, icao24: str, start: datetime, end: datetime) -> str | None:
        return None

    def stale_candidates(self, older_than: timedelta, limit: int = 50) -> list[str]:
        now = datetime.now(UTC)
        return [
            r.dedupe_key
            for r in self.events.values()
            if r.status == "candidate" and r.classified_at is None and r.detected_at < now - older_than
        ][:limit]

    def ping(self) -> bool:
        return True

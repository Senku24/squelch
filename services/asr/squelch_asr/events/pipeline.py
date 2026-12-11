"""The two stages of docs/BUSINESS_LOGIC.md §3.2, independent of Kafka so they can be tested with
a fake store and a fake producer.

Detector (rule stage):  transcripts / attributions / positions.fused -> event row (candidate)
                        -> `events.candidate` (only when a new row was created)
Classifier (LLM stage): `events.candidate` (and the sweeper) -> reject | awaiting review |
                        confirmed | published (+ outbox `events.confirmed`)
"""

from __future__ import annotations

import logging
import time
from collections.abc import Callable
from datetime import UTC, datetime, timedelta
from typing import Any

from ._infra import log_extra
from .classifier import ClassifyContext, EventClassifier, RulesClassifier, WindowLine
from .config import Settings
from .context import AttributionCache, TranscriptCache, merge_lines
from .dedupe import mergeable
from .llm import LLMError
from .models import (
    SEVERITY,
    AttributionMsg,
    Candidate,
    Classification,
    EventType,
    PositionMsg,
    RuleHit,
    Severity,
    TranscriptMsg,
    requires_review,
)
from .rules import PositionTracker, match_transcript
from .store import AUTOPUBLISH_VALUES, EventRow, EventStore, UpsertResult
from .text import iso, normalize_callsign

log = logging.getLogger(__name__)

TOPIC_CANDIDATE = "events.candidate"

Publish = Callable[[str, str, dict[str, Any], str | None], None]  # topic, key, value, trace_id


def candidate_message(res: UpsertResult, c: Candidate) -> dict[str, Any]:
    """`events.candidate` payload (contracts/schemas/topics.schema.json)."""
    return {
        "schema_version": 1,
        "dedupe_key": res.dedupe_key,
        "type": c.type.value,
        "severity": c.severity.value,
        "icao24": c.icao24,
        "feed_id": c.feed_id,
        "transmission_ids": list(c.transmission_ids),
        "detected_at": iso(c.detected_at),
    }


def build_candidates(
    hits: list[RuleHit],
    *,
    detected_at: datetime,
    feed_id: str | None,
    icao24: str | None,
    callsign: str | None,
    transmission_ids: list[str],
    signal_from: datetime | None = None,
    signal_to: datetime | None = None,
    lat: float | None = None,
    lon: float | None = None,
    trace_id: str | None = None,
) -> list[Candidate]:
    """One candidate per incident in a signal. Hits in the same incident family fold into the
    highest-priority one (a "Mayday ... bird strike" call is one emergency, with both rules kept
    for the title); unrelated hits (rare) become their own candidates."""
    out: list[Candidate] = []
    for h in hits:  # already in priority order
        host = next((c for c in out if mergeable(c.type, h.type)), None)
        if host is not None:
            host.rules.append(h.rule)
            host.confidence = max(host.confidence, h.confidence)
            host.quote = host.quote or h.quote
            continue
        out.append(
            Candidate(
                type=h.type,
                severity=SEVERITY[h.type],
                detected_at=detected_at,
                feed_id=feed_id,
                icao24=icao24,
                callsign=callsign,
                transmission_ids=list(transmission_ids),
                rules=[h.rule],
                confidence=h.confidence,
                quote=h.quote,
                signal_from=signal_from,
                signal_to=signal_to,
                lat=lat,
                lon=lon,
                trace_id=trace_id,
            )
        )
    return out


class Detector:
    def __init__(
        self,
        store: EventStore,
        publish: Publish,
        settings: Settings,
        metrics: Any,
        tracker: PositionTracker | None = None,
        transcripts: TranscriptCache | None = None,
        attributions: AttributionCache | None = None,
    ) -> None:
        self.store = store
        self.publish = publish
        self.s = settings
        self.m = metrics
        self.tracker = tracker if tracker is not None else PositionTracker()
        self.transcripts = transcripts if transcripts is not None else TranscriptCache()
        self.attributions = attributions if attributions is not None else AttributionCache()
        self._banter_last: dict[str, datetime] = {}

    # ----- inputs -----

    def on_transcript(
        self, msg: TranscriptMsg, trace_id: str | None = None, fallback_ts: datetime | None = None
    ) -> list[UpsertResult]:
        times = self.store.transmission_times([msg.transmission_id])
        start, end = (
            (times[msg.transmission_id][0], times[msg.transmission_id][1])
            if msg.transmission_id in times
            else (None, None)
        )
        if start is None:
            # Not stored yet (or a test feed): use the message time. Replays then still land in
            # the same 120 s bucket only if the timestamp is the same; normal operation has it.
            start = fallback_ts or datetime.now(UTC)
        callsigns = tuple(c for c in (normalize_callsign(x) for x in msg.callsigns) if c)
        self.transcripts.add(msg.feed_id, WindowLine(msg.transmission_id, start, msg.speaker_role, callsigns, msg.text))

        hits = match_transcript(msg.text, runway_conflict=lambda: self._runway_conflict(msg.feed_id, start))
        if not hits:
            return []
        hits = self._banter_gate(msg.feed_id, start, hits)
        if not hits:
            return []

        icao = self._icao_for(msg.transmission_id)
        callsign = callsigns[0] if callsigns else None
        if self.store.is_blocked(icao, callsign):
            log.info(
                "candidate dropped: blocked aircraft",
                extra=log_extra(trace_id=trace_id, feed_id=msg.feed_id, transmission_id=msg.transmission_id),
            )
            return []
        cands = build_candidates(
            hits,
            detected_at=start,
            feed_id=msg.feed_id,
            icao24=icao,
            callsign=callsign,
            transmission_ids=[msg.transmission_id],
            signal_from=start,
            signal_to=end or start,
            trace_id=trace_id,
        )
        return [r for c in cands if (r := self._emit(c)) is not None]

    def on_attribution(self, msg: AttributionMsg) -> None:
        self.attributions.put(msg.transmission_id, msg.icao24)
        if msg.icao24:
            self.store.fill_icao(msg.transmission_id, msg.icao24)

    def on_position(self, pos: PositionMsg, trace_id: str | None = None) -> list[UpsertResult]:
        hits = self.tracker.observe(pos)
        if not hits:
            return []
        if self.store.is_blocked(pos.icao24, pos.callsign):  # fusion already drops them; belt and braces
            return []
        cands = build_candidates(
            hits,
            detected_at=pos.ts,
            feed_id=None,
            icao24=pos.icao24,
            callsign=pos.callsign,
            transmission_ids=[],
            lat=pos.lat,
            lon=pos.lon,
            trace_id=trace_id,
        )
        return [r for c in cands if (r := self._emit(c)) is not None]

    # ----- helpers -----

    def _icao_for(self, transmission_id: str) -> str | None:
        known, icao = self.attributions.get(transmission_id)
        if known:
            return icao
        return self.store.attribution_for(transmission_id)

    def _runway_conflict(self, feed_id: str, at: datetime) -> bool:
        info = self.store.feed_info(feed_id)
        if not info or not info[1]:
            return False
        ap = next((a for a in self.store.airports() if a.icao == info[1]), None)
        return ap is not None and self.tracker.runway_conflict(ap.lat, ap.lon, at)

    def _banter_gate(self, feed_id: str, at: datetime, hits: list[RuleHit]) -> list[RuleHit]:
        if not any(h.type is EventType.BANTER for h in hits):
            return hits
        last = self._banter_last.get(feed_id)
        if last is not None and abs(at - last) < self.s.banter_cooldown:
            return [h for h in hits if h.type is not EventType.BANTER]
        self._banter_last[feed_id] = at
        return hits

    def _emit(self, c: Candidate) -> UpsertResult | None:
        res = self.store.upsert_candidate(c, self.s.incident_window, self.s.replay_pad, self.s.replay_max)
        if res is None:
            return None
        extra = log_extra(
            trace_id=c.trace_id,
            feed_id=c.feed_id,
            event_id=res.event_id,
            dedupe_key=res.dedupe_key,
            transmission_id=c.transmission_ids[0] if c.transmission_ids else None,
            type=c.type.value,
            rules=c.rules,
            created=res.created,
        )
        if res.created:
            self.m.candidates.labels(type=c.type.value).inc()
            self.publish(TOPIC_CANDIDATE, res.dedupe_key, candidate_message(res, c), c.trace_id)
            log.info("event candidate", extra=extra)
        else:
            log.info("signal joined existing event", extra=extra)
        return res


class Classifier:
    def __init__(
        self,
        store: EventStore,
        settings: Settings,
        metrics: Any,
        llm: EventClassifier | None = None,
        tracker: PositionTracker | None = None,
        transcripts: TranscriptCache | None = None,
        clock: Callable[[], datetime] = lambda: datetime.now(UTC),
        sleep: Callable[[float], None] = time.sleep,
    ) -> None:
        self.store = store
        self.s = settings
        self.m = metrics
        self.llm = llm
        self.rules = RulesClassifier(settings.min_confidence)
        self.tracker = tracker
        self.transcripts = transcripts if transcripts is not None else TranscriptCache()
        self.clock = clock
        self.sleep = sleep

    def handle(self, dedupe_key: str, *, wait: bool = True, trace_id: str | None = None) -> str:
        """Classify one candidate. Returns the outcome: skip | retry | rejected | awaiting_review |
        confirmed | published. Idempotent: anything but an unclassified candidate is skipped."""
        row = self.store.load(dedupe_key=dedupe_key)
        if row is None or row.status != "candidate" or row.classified_at is not None:
            return "skip"
        if wait:
            due = row.detected_at + self.s.classify_delay
            delay = (due - self.clock()).total_seconds()
            if delay > 0:
                self.sleep(min(delay, self.s.classify_delay.total_seconds()))
                row = self.store.load(dedupe_key=dedupe_key) or row  # pick up merged signals
                if row.status != "candidate" or row.classified_at is not None:
                    return "skip"

        ctx = self.context(row)
        attempts = self.store.record_attempt(row.id)
        cls: Classification
        if self.llm is not None:
            try:
                cls = self.llm.classify(ctx)
            except LLMError as e:
                if attempts < self.s.max_classify_attempts:
                    log.warning(
                        "classifier failed; will retry",
                        extra=log_extra(
                            trace_id=trace_id, event_id=row.id, dedupe_key=dedupe_key, err=str(e), attempts=attempts
                        ),
                    )
                    return "retry"
                log.warning(
                    "classifier failed; using rules",
                    extra=log_extra(
                        trace_id=trace_id, event_id=row.id, dedupe_key=dedupe_key, err=str(e), attempts=attempts
                    ),
                )
                cls = self.rules.classify(ctx)
        else:
            self.m.llm_calls.labels(result="skipped").inc()
            cls = self.rules.classify(ctx)

        outcome = self.apply(row, cls)
        log.info(
            "candidate classified",
            extra=log_extra(
                trace_id=trace_id,
                event_id=row.id,
                dedupe_key=dedupe_key,
                feed_id=row.feed_id,
                type=row.type.value,
                outcome=outcome,
                classifier=cls.classifier,
                confidence=round(cls.confidence, 3),
                reason=cls.reason,
            ),
        )
        return outcome

    def apply(self, row: EventRow, cls: Classification) -> str:
        t = row.type.value
        if not cls.is_event:
            ok = self.store.reject(row.id, cls)
            if ok:
                self.m.rejected.labels(type=t).inc()
            return "rejected" if ok else "skip"
        if requires_review(row.type, row.severity):
            ok = self.store.request_review(row.id, cls)
            if ok:
                self.m.confirmed.labels(type=t).inc()
            return "awaiting_review" if ok else "skip"
        publish = should_autopublish(row.severity, self.store.autopublish_max())
        res = self.store.confirm(row.id, cls, publish)
        if res is None:
            return "skip"
        self.m.confirmed.labels(type=t).inc()
        if isinstance(res, dict):
            self.m.published.labels(type=t).inc()
            return "published"
        return "confirmed"

    def context(self, row: EventRow) -> ClassifyContext:
        now = self.clock()
        start = row.detected_at - self.s.window_before
        end = min(now, row.detected_at + self.s.window_after)
        times = self.store.transmission_times(row.transmission_ids)
        feeds = sorted({f for f in [row.feed_id, *(v[2] for v in times.values())] if f})
        lines = merge_lines(self.transcripts.window(feeds, start, end), self.store.window(feeds, start, end))
        info = self.store.feed_info(row.feed_id) if row.feed_id else None
        summary = None
        icao = row.icao24
        if icao is None and row.callsign and self.tracker is not None:
            icao = self.tracker.find_by_callsign(row.callsign)  # context only, never stored
        if icao:
            pstart, pend = row.detected_at - timedelta(minutes=3), end
            if self.tracker is not None:
                summary = self.tracker.summary(icao, pstart, pend)
            if summary is None:
                summary = self.store.position_summary(icao, pstart, pend)
        return ClassifyContext(
            event_type=row.type,
            severity=row.severity,
            detected_at=row.detected_at,
            callsign=row.callsign,
            airport_icao=row.airport_icao,
            feed_label=info[0] if info else None,
            rules=list(row.rules),
            rule_confidence=row.rule_confidence,
            rule_quote=row.quote,
            transcript=lines,
            positions_summary=summary,
            linked_transmission_ids=list(row.transmission_ids),
        )

    def sweep(self) -> int:
        """Classify candidates that missed their `events.candidate` message (or are due a retry)."""
        n = 0
        for key in self.store.stale_candidates(self.s.sweep_after):
            if self.handle(key, wait=False) not in ("skip", "retry"):
                n += 1
        return n


def should_autopublish(severity: Severity, flag: str) -> bool:
    """Low/medium publish without review when the `events_autopublish_max_severity` flag allows
    ("none" | "low" | "medium"); high never does."""
    if severity is Severity.HIGH or flag not in AUTOPUBLISH_VALUES or flag == "none":
        return False
    return severity.rank <= Severity(flag).rank

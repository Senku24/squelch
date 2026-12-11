"""Persistence for the event worker.

`EventStore` is the interface the pipeline uses; `PostgresEventStore` implements it with psycopg 3.
Every status change is a conditional `UPDATE ... WHERE status = <expected>` (docs/BACKEND.md §6) on
top of the schema's forward-only trigger, and publishing writes the `events.confirmed` outbox row
in the same transaction (the API's outbox relay drains all topics to Redpanda).

High severity never leaves `candidate` here: the schema requires `reviewed_by` for a high event to
be `confirmed`, so the worker fills the card text, sets `review_requested_at` and leaves the
transition to the admin review endpoint (candidate -> confirmed -> published, with reviewer).
"""

from __future__ import annotations

import logging
import threading
import time
import uuid
from dataclasses import dataclass, field
from datetime import datetime, timedelta
from typing import Any, Protocol

from .classifier import WindowLine
from .dedupe import OpenEvent, choose_merge_target, dedupe_key, outranks
from .models import Candidate, Classification, EventType, PositionMsg, Severity
from .rules import haversine_km, summarize_positions

log = logging.getLogger(__name__)

AUTOPUBLISH_FLAG = "events_autopublish_max_severity"
AUTOPUBLISH_VALUES = ("none", "low", "medium")  # high never auto-publishes
TOPIC_CONFIRMED = "events.confirmed"
UPSERT_LOCK = "squelch.events.upsert"


def new_id() -> str:
    gen = getattr(uuid, "uuid7", uuid.uuid4)  # uuid7 on Python 3.14+
    return str(gen())


@dataclass(slots=True)
class EventRow:
    id: str
    type: EventType
    severity: Severity
    status: str
    dedupe_key: str
    detected_at: datetime
    icao24: str | None = None
    callsign: str | None = None
    feed_id: str | None = None
    airport_icao: str | None = None
    rules: list[str] = field(default_factory=list)
    rule_confidence: float = 0.0
    quote: str | None = None
    title: str | None = None
    summary: str | None = None
    replay_from: datetime | None = None
    replay_to: datetime | None = None
    last_signal_at: datetime | None = None
    classified_at: datetime | None = None
    classify_attempts: int = 0
    review_requested_at: datetime | None = None
    transmission_ids: list[str] = field(default_factory=list)


@dataclass(frozen=True, slots=True)
class UpsertResult:
    event_id: str
    dedupe_key: str
    created: bool
    status: str


@dataclass(frozen=True, slots=True)
class Airport:
    icao: str
    lat: float
    lon: float
    elevation_ft: int


class EventStore(Protocol):
    def upsert_candidate(
        self, c: Candidate, incident_window: timedelta, replay_pad: timedelta, replay_max: timedelta
    ) -> UpsertResult | None: ...
    def load(self, *, dedupe_key: str | None = None, event_id: str | None = None) -> EventRow | None: ...
    def record_attempt(self, event_id: str) -> int: ...
    def reject(self, event_id: str, c: Classification) -> bool: ...
    def request_review(self, event_id: str, c: Classification) -> bool: ...
    def confirm(self, event_id: str, c: Classification, publish: bool) -> dict[str, Any] | None | bool: ...
    def autopublish_max(self) -> str: ...
    def window(self, feed_ids: list[str], start: datetime, end: datetime) -> list[WindowLine]: ...
    def transmission_times(self, ids: list[str]) -> dict[str, tuple[datetime, datetime | None, str]]: ...
    def feed_info(self, feed_id: str) -> tuple[str, str | None] | None: ...
    def airports(self) -> list[Airport]: ...
    def attribution_for(self, transmission_id: str) -> str | None: ...
    def fill_icao(self, transmission_id: str, icao24: str) -> int: ...
    def is_blocked(self, icao24: str | None, callsign: str | None) -> bool: ...
    def position_summary(self, icao24: str, start: datetime, end: datetime) -> str | None: ...
    def stale_candidates(self, older_than: timedelta, limit: int = 50) -> list[str]: ...
    def ping(self) -> bool: ...


def nearest_airport(airports: list[Airport], lat: float, lon: float, max_km: float) -> Airport | None:
    best, best_d = None, max_km
    for a in airports:
        d = haversine_km(lat, lon, a.lat, a.lon)
        if d <= best_d:
            best, best_d = a, d
    return best


def replay_bounds(
    cur_from: datetime | None,
    cur_to: datetime | None,
    sig_from: datetime | None,
    sig_to: datetime | None,
    pad: timedelta,
    cap: timedelta,
) -> tuple[datetime | None, datetime | None]:
    """Grow the replay window to cover new signals (padded), never past `cap` long."""
    new_from = sig_from - pad if sig_from else None
    new_to = sig_to + pad if sig_to else None
    f = min(x for x in (cur_from, new_from) if x is not None) if (cur_from or new_from) else None
    t = max(x for x in (cur_to, new_to) if x is not None) if (cur_to or new_to) else None
    if f is not None and t is not None:
        t = max(t, f)
        if t - f > cap:
            t = f + cap
    return f, t


_ROW_COLS = """id::text, type, severity::text, status::text, dedupe_key, detected_at, icao24, callsign,
    feed_id::text, airport_icao, rules, rule_confidence, quote, title, summary, replay_from, replay_to,
    last_signal_at, classified_at, classify_attempts, review_requested_at"""


def _row(r: tuple[Any, ...]) -> EventRow:
    return EventRow(
        id=r[0],
        type=EventType(r[1]),
        severity=Severity(r[2]),
        status=r[3],
        dedupe_key=r[4],
        detected_at=r[5],
        icao24=r[6],
        callsign=r[7],
        feed_id=r[8],
        airport_icao=r[9],
        rules=list(r[10] or []),
        rule_confidence=float(r[11] or 0.0),
        quote=r[12],
        title=r[13],
        summary=r[14],
        replay_from=r[15],
        replay_to=r[16],
        last_signal_at=r[17],
        classified_at=r[18],
        classify_attempts=int(r[19] or 0),
        review_requested_at=r[20],
    )


class PostgresEventStore:
    def __init__(self, dsn: str, nearest_airport_km: float = 60.0, min_size: int = 1, max_size: int = 4) -> None:
        from psycopg_pool import ConnectionPool

        self.pool = ConnectionPool(dsn, min_size=min_size, max_size=max_size, open=True, kwargs={"autocommit": False})
        self.nearest_airport_km = nearest_airport_km
        self._lock = threading.Lock()
        self._flag: tuple[float, str] | None = None
        self._feeds: dict[str, tuple[str, str | None] | None] = {}
        self._airports: tuple[float, list[Airport]] | None = None

    def close(self) -> None:
        self.pool.close()

    def ping(self) -> bool:
        with self.pool.connection(timeout=2) as conn:
            conn.execute("SELECT 1")
        return True

    # ----- rule stage -----

    def upsert_candidate(
        self, c: Candidate, incident_window: timedelta, replay_pad: timedelta, replay_max: timedelta
    ) -> UpsertResult | None:
        feed = self.feed_info(c.feed_id) if c.feed_id else None
        feed_id = c.feed_id if feed is not None else None
        airport = feed[1] if feed else None
        if airport is None and c.lat is not None and c.lon is not None:
            ap = nearest_airport(self.airports(), c.lat, c.lon, self.nearest_airport_km)
            airport = ap.icao if ap else None
        signal_at = c.signal_to or c.detected_at

        with self.pool.connection() as conn, conn.transaction():
            # Candidates are rare (rule hits only): one lock serialises the find-or-create so two
            # workers never open two rows for one incident.
            conn.execute("SELECT pg_advisory_xact_lock(hashtext(%s))", (UPSERT_LOCK,))
            rows = conn.execute(
                """SELECT id::text, type, status::text, icao24, callsign, feed_id::text, last_signal_at,
                          classified_at, replay_from, replay_to
                   FROM event
                   WHERE status IN ('candidate', 'confirmed', 'published')
                     AND last_signal_at BETWEEN %(lo)s AND %(hi)s
                     AND (icao24 = %(icao)s OR callsign = %(cs)s OR feed_id = %(feed)s::uuid)
                   ORDER BY last_signal_at DESC
                   LIMIT 20""",
                {
                    "lo": c.detected_at - incident_window,
                    "hi": c.detected_at + incident_window,
                    "icao": c.icao24,
                    "cs": c.callsign,
                    "feed": feed_id,
                },
            ).fetchall()
            extra = {r[0]: r for r in rows}
            open_rows = [OpenEvent(r[0], EventType(r[1]), r[2], r[3], r[4], r[5], r[6]) for r in rows]
            target = choose_merge_target(
                open_rows,
                event_type=c.type,
                icao24=c.icao24,
                callsign=c.callsign,
                feed_id=feed_id,
                at=c.detected_at,
                incident_window=incident_window,
            )
            if target is not None:
                r = extra[target.id]
                f, t = replay_bounds(r[8], r[9], c.signal_from, c.signal_to, replay_pad, replay_max)
                upgrade = r[2] == "candidate" and r[7] is None and outranks(c.type, target.type)
                conn.execute(
                    """UPDATE event SET
                         last_signal_at = GREATEST(last_signal_at, %(sig)s),
                         rules = ARRAY(SELECT DISTINCT unnest(rules || %(rules)s::text[]) ORDER BY 1),
                         rule_confidence = GREATEST(rule_confidence, %(conf)s),
                         callsign = COALESCE(callsign, %(cs)s),
                         icao24 = CASE WHEN status = 'published' THEN icao24 ELSE COALESCE(icao24, %(icao)s) END,
                         feed_id = COALESCE(feed_id, %(feed)s::uuid),
                         airport_icao = COALESCE(airport_icao, %(ap)s),
                         quote = COALESCE(quote, %(quote)s),
                         replay_from = %(rf)s,
                         replay_to = %(rt)s,
                         type = CASE WHEN %(upgrade)s THEN %(type)s ELSE type END,
                         severity = CASE WHEN %(upgrade)s AND %(sev)s::severity > severity THEN %(sev)s::severity ELSE severity END
                       WHERE id = %(id)s::uuid""",
                    {
                        "sig": signal_at,
                        "rules": c.rules,
                        "conf": c.confidence,
                        "cs": c.callsign,
                        "icao": c.icao24,
                        "feed": feed_id,
                        "ap": airport,
                        "quote": c.quote,
                        "rf": f,
                        "rt": t,
                        "upgrade": upgrade,
                        "type": c.type.value,
                        "sev": c.severity.value,
                        "id": target.id,
                    },
                )
                self._link(conn, target.id, c.transmission_ids)
                key = conn.execute("SELECT dedupe_key FROM event WHERE id = %s::uuid", (target.id,)).fetchone()
                return UpsertResult(target.id, key[0] if key else "", False, target.status)

            key = dedupe_key(c.type, c.subject, c.detected_at)
            f, t = replay_bounds(
                None, None, c.signal_from or c.detected_at, c.signal_to or c.detected_at, replay_pad, replay_max
            )
            eid = new_id()
            got = conn.execute(
                """INSERT INTO event (id, type, severity, dedupe_key, status, icao24, callsign, feed_id,
                                      airport_icao, detected_at, last_signal_at, rules, rule_confidence,
                                      quote, replay_from, replay_to)
                   VALUES (%s::uuid, %s, %s::severity, %s, 'candidate', %s, %s, %s::uuid, %s, %s, %s, %s, %s, %s, %s, %s)
                   ON CONFLICT (dedupe_key) DO NOTHING
                   RETURNING id::text""",
                (
                    eid,
                    c.type.value,
                    c.severity.value,
                    key,
                    c.icao24,
                    c.callsign,
                    feed_id,
                    airport,
                    c.detected_at,
                    signal_at,
                    c.rules,
                    c.confidence,
                    c.quote,
                    f,
                    t,
                ),
            ).fetchone()
            if got is None:
                # Replay of signals already stored: same key, same row; nothing new to classify.
                ex = conn.execute("SELECT id::text, status::text FROM event WHERE dedupe_key = %s", (key,)).fetchone()
                if ex is None:
                    return None
                self._link(conn, ex[0], c.transmission_ids)
                return UpsertResult(ex[0], key, False, ex[1])
            self._link(conn, eid, c.transmission_ids)
            return UpsertResult(eid, key, True, "candidate")

    @staticmethod
    def _link(conn: Any, event_id: str, transmission_ids: list[str]) -> None:
        if not transmission_ids:
            return
        # Only transmissions ingest has stored (FK); unknown ids are skipped, not fatal.
        conn.execute(
            """INSERT INTO event_transmission (event_id, transmission_id)
               SELECT %s::uuid, id FROM transmission WHERE id = ANY(%s)
               ON CONFLICT DO NOTHING""",
            (event_id, transmission_ids),
        )

    # ----- classifier stage -----

    def load(self, *, dedupe_key: str | None = None, event_id: str | None = None) -> EventRow | None:
        with self.pool.connection() as conn:
            if event_id is not None:
                r = conn.execute(f"SELECT {_ROW_COLS} FROM event WHERE id = %s::uuid", (event_id,)).fetchone()
            else:
                r = conn.execute(f"SELECT {_ROW_COLS} FROM event WHERE dedupe_key = %s", (dedupe_key,)).fetchone()
            if r is None:
                return None
            row = _row(r)
            tx = conn.execute(
                """SELECT et.transmission_id FROM event_transmission et
                   JOIN transmission t ON t.id = et.transmission_id
                   WHERE et.event_id = %s::uuid ORDER BY t.start_ts""",
                (row.id,),
            ).fetchall()
            row.transmission_ids = [x[0] for x in tx]
            return row

    def record_attempt(self, event_id: str) -> int:
        with self.pool.connection() as conn:
            r = conn.execute(
                "UPDATE event SET classify_attempts = classify_attempts + 1 WHERE id = %s::uuid RETURNING classify_attempts",
                (event_id,),
            ).fetchone()
            return int(r[0]) if r else 0

    _TEXT_SET = """title = %(title)s, summary = %(summary)s, quote = COALESCE(%(quote)s, quote),
        classified_at = now(), classifier = %(classifier)s, llm_confidence = %(conf)s"""

    @staticmethod
    def _text_params(event_id: str, c: Classification) -> dict[str, Any]:
        return {
            "id": event_id,
            "title": c.title,
            "summary": c.summary,
            "quote": c.quote,
            "classifier": c.classifier,
            "conf": c.confidence,
        }

    def reject(self, event_id: str, c: Classification) -> bool:
        with self.pool.connection() as conn:
            r = conn.execute(
                f"""UPDATE event SET status = 'rejected', {self._TEXT_SET}
                    WHERE id = %(id)s::uuid AND status = 'candidate' AND classified_at IS NULL
                    RETURNING id""",
                self._text_params(event_id, c),
            ).fetchone()
            return r is not None

    def request_review(self, event_id: str, c: Classification) -> bool:
        with self.pool.connection() as conn:
            r = conn.execute(
                f"""UPDATE event SET {self._TEXT_SET}, review_requested_at = now()
                    WHERE id = %(id)s::uuid AND status = 'candidate' AND classified_at IS NULL
                    RETURNING id""",
                self._text_params(event_id, c),
            ).fetchone()
            return r is not None

    def confirm(self, event_id: str, c: Classification, publish: bool) -> dict[str, Any] | None | bool:
        """candidate -> confirmed, and -> published with its outbox row when `publish`, all in one
        transaction. Returns the published Event payload, True if only confirmed, None if the
        event was no longer an unclassified candidate (another worker got there first)."""
        with self.pool.connection() as conn, conn.transaction():
            r = conn.execute(
                f"""UPDATE event SET status = 'confirmed', {self._TEXT_SET}
                    WHERE id = %(id)s::uuid AND status = 'candidate' AND classified_at IS NULL
                      AND severity <> 'high' AND type <> 'hijack'
                    RETURNING id""",
                self._text_params(event_id, c),
            ).fetchone()
            if r is None:
                return None
            if not publish:
                return True
            p = conn.execute(
                """UPDATE event SET status = 'published', published_at = now()
                   WHERE id = %s::uuid AND status = 'confirmed' AND severity <> 'high' AND type <> 'hijack'
                   RETURNING event_payload(id)""",
                (event_id,),
            ).fetchone()
            if p is None:
                return True
            conn.execute(
                "INSERT INTO outbox (topic, key, payload) VALUES (%s, %s, %s)",
                (TOPIC_CONFIRMED, event_id, _jsonb(p[0])),
            )
            return p[0]

    def autopublish_max(self) -> str:
        now = time.monotonic()
        with self._lock:
            if self._flag and now - self._flag[0] < 30:
                return self._flag[1]
        value = "medium"
        try:
            with self.pool.connection() as conn:
                r = conn.execute("SELECT value FROM flag WHERE key = %s", (AUTOPUBLISH_FLAG,)).fetchone()
            if r is not None:
                v = r[0]
                v = v if isinstance(v, str) else str(v)
                value = v if v in AUTOPUBLISH_VALUES else "none"  # unknown values fail safe
        except Exception:
            log.warning("flag read failed", exc_info=True)
            with self._lock:
                if self._flag:
                    return self._flag[1]
        with self._lock:
            self._flag = (now, value)
        return value

    # ----- context -----

    def window(self, feed_ids: list[str], start: datetime, end: datetime) -> list[WindowLine]:
        if not feed_ids:
            return []
        with self.pool.connection() as conn:
            rows = conn.execute(
                """SELECT t.id, t.start_ts, tr.speaker_role::text, tr.callsigns, tr.text
                   FROM transmission t
                   JOIN LATERAL (
                     SELECT text, speaker_role, callsigns FROM transcript
                     WHERE transmission_id = t.id
                     ORDER BY model_rank DESC, created_at DESC LIMIT 1
                   ) tr ON true
                   WHERE t.feed_id = ANY(%s::uuid[]) AND t.start_ts BETWEEN %s AND %s
                   ORDER BY t.start_ts
                   LIMIT 120""",
                (feed_ids, start, end),
            ).fetchall()
        return [WindowLine(r[0], r[1], r[2] or "unknown", tuple(r[3] or ()), r[4]) for r in rows]

    def transmission_times(self, ids: list[str]) -> dict[str, tuple[datetime, datetime | None, str]]:
        if not ids:
            return {}
        with self.pool.connection() as conn:
            rows = conn.execute(
                "SELECT id, start_ts, end_ts, feed_id::text FROM transmission WHERE id = ANY(%s)", (ids,)
            ).fetchall()
        return {r[0]: (r[1], r[2], r[3]) for r in rows}

    def feed_info(self, feed_id: str) -> tuple[str, str | None] | None:
        with self._lock:
            if feed_id in self._feeds:
                return self._feeds[feed_id]
        with self.pool.connection() as conn:
            r = conn.execute(
                """SELECT f.label, fa.airport_icao FROM feed f JOIN facility fa ON fa.id = f.facility_id
                   WHERE f.id = %s::uuid""",
                (feed_id,),
            ).fetchone()
        info = (r[0], r[1]) if r else None
        with self._lock:
            self._feeds[feed_id] = info
        return info

    def airports(self) -> list[Airport]:
        now = time.monotonic()
        with self._lock:
            if self._airports and now - self._airports[0] < 3600:
                return self._airports[1]
        with self.pool.connection() as conn:
            rows = conn.execute("SELECT icao, lat, lon, coalesce(elevation_ft, 0) FROM airport").fetchall()
        aps = [Airport(r[0], float(r[1]), float(r[2]), int(r[3])) for r in rows]
        with self._lock:
            self._airports = (now, aps)
        return aps

    def elevation_ft(self, lat: float, lon: float) -> int:
        ap = nearest_airport(self.airports(), lat, lon, self.nearest_airport_km)
        return ap.elevation_ft if ap else 0

    def attribution_for(self, transmission_id: str) -> str | None:
        with self.pool.connection() as conn:
            r = conn.execute(
                """SELECT icao24 FROM attribution WHERE transmission_id = %s
                   ORDER BY created_at DESC LIMIT 1""",
                (transmission_id,),
            ).fetchone()
        return r[0] if r and r[0] else None

    def fill_icao(self, transmission_id: str, icao24: str) -> int:
        """A late attribution names the aircraft of an event that only had a callsign or feed.
        Never changes an aircraft already set, and never touches a published event."""
        with self.pool.connection() as conn:
            r = conn.execute(
                """UPDATE event e SET icao24 = %s
                   FROM event_transmission et
                   WHERE et.event_id = e.id AND et.transmission_id = %s
                     AND e.icao24 IS NULL AND e.status IN ('candidate', 'confirmed')
                   RETURNING e.id""",
                (icao24, transmission_id),
            ).fetchall()
        return len(r)

    def is_blocked(self, icao24: str | None, callsign: str | None) -> bool:
        if not icao24 and not callsign:
            return False
        with self.pool.connection() as conn:
            r = conn.execute(
                """SELECT 1 FROM blocked_aircraft
                   WHERE (%(icao)s::text IS NOT NULL AND icao24 = %(icao)s)
                      OR (%(cs)s::text IS NOT NULL AND upper(replace(registration, '-', '')) = %(cs)s)
                   LIMIT 1""",
                {"icao": icao24, "cs": callsign},
            ).fetchone()
        return r is not None

    def position_summary(self, icao24: str, start: datetime, end: datetime) -> str | None:
        with self.pool.connection() as conn:
            rows = conn.execute(
                """SELECT icao24, ts, lat, lon, alt_ft, gs_kt, track_deg, vrate_fpm, squawk, callsign,
                          on_ground, coalesce(phase, 'unknown')
                   FROM aircraft_position WHERE icao24 = %s AND ts BETWEEN %s AND %s
                   ORDER BY ts LIMIT 900""",
                (icao24, start, end),
            ).fetchall()
        if not rows:
            return None
        pts = [PositionMsg(*r) for r in rows]
        return summarize_positions(pts)

    def stale_candidates(self, older_than: timedelta, limit: int = 50) -> list[str]:
        with self.pool.connection() as conn:
            rows = conn.execute(
                """SELECT dedupe_key FROM event
                   WHERE status = 'candidate' AND classified_at IS NULL AND detected_at < now() - %s
                   ORDER BY detected_at LIMIT %s""",
                (older_than, limit),
            ).fetchall()
        return [r[0] for r in rows]


def _jsonb(v: Any) -> Any:
    from psycopg.types.json import Jsonb

    return Jsonb(v)

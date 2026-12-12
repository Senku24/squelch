"""Postgres reads for attribution: feed context, candidate aircraft, previous transmission."""

from __future__ import annotations

import json
import threading
import time
from dataclasses import dataclass
from datetime import datetime, timedelta
from typing import Any, Protocol

from .geo import Area, facility_area
from .scorer import Candidate, PreviousTx

CANDIDATE_BEFORE_S = 5.0  # window = [start - 5 s, end + 2 s]
CANDIDATE_AFTER_S = 2.0
SQUAWK_LOOKBACK_S = 60.0  # "squawk changed recently"


@dataclass(frozen=True)
class FeedContext:
    feed_id: str
    kind: str
    label: str
    facility_kind: str
    area: Area | None
    magvar_deg: float = 0.0


class AttributionRepo(Protocol):
    def feed_context(self, feed_id: str) -> FeedContext | None: ...

    def candidates(self, ctx: FeedContext, start: datetime, end: datetime) -> list[Candidate]: ...

    def previous(self, feed_id: str, transmission_id: str, start: datetime) -> PreviousTx | None: ...

    def blocked(self) -> frozenset[str]: ...


CANDIDATES_SQL = """
SELECT p.icao24, p.ts, p.lat, p.lon, p.track_deg, p.squawk, p.callsign, p.phase, p.on_ground
FROM aircraft_position p
WHERE p.ts BETWEEN %(from)s AND %(to)s
  AND p.lat BETWEEN %(min_lat)s AND %(max_lat)s
  AND p.lon BETWEEN %(min_lon)s AND %(max_lon)s
  AND NOT EXISTS (SELECT 1 FROM blocked_aircraft b WHERE b.icao24 = p.icao24)
  AND NOT EXISTS (SELECT 1 FROM aircraft ac JOIN blocked_aircraft b ON b.registration = ac.registration
                  WHERE ac.icao24 = p.icao24)
ORDER BY p.icao24, p.ts
"""

PREVIOUS_SQL = """
SELECT t.id, t.end_ts, tr.speaker_role::text, tr.callsigns, at.icao24, at.score
FROM transmission t
LEFT JOIN LATERAL (SELECT speaker_role, callsigns FROM transcript x WHERE x.transmission_id = t.id
                   ORDER BY x.model_rank DESC, x.created_at DESC LIMIT 1) tr ON true
LEFT JOIN LATERAL (SELECT icao24, score FROM attribution y WHERE y.transmission_id = t.id
                   ORDER BY y.created_at DESC LIMIT 1) at ON true
WHERE t.feed_id = %(feed)s AND t.start_ts < %(start)s AND t.end_ts IS NOT NULL AND t.id <> %(id)s
  AND t.start_ts > %(start)s - interval '3 minutes'
ORDER BY t.start_ts DESC
LIMIT 1
"""

FEED_SQL = """
SELECT f.id::text, f.kind::text, f.label, fa.kind::text, fa.geometry_geojson, a.lat, a.lon
FROM feed f
JOIN facility fa ON fa.id = f.facility_id
LEFT JOIN airport a ON a.icao = fa.airport_icao
WHERE f.id = %s
"""

BLOCKED_SQL = """
SELECT icao24 FROM blocked_aircraft WHERE icao24 IS NOT NULL
UNION
SELECT ac.icao24 FROM aircraft ac JOIN blocked_aircraft b ON b.registration = ac.registration
"""


def build_candidates(rows: list[tuple[Any, ...]], area: Area, start: datetime, end: datetime,
                     blocked: frozenset[str] = frozenset()) -> list[Candidate]:
    """Group position rows per aircraft: a candidate was inside the area during [start-5s, end+2s].
    Features use its latest fix in that window; squawk change looks back 60 s."""
    w0 = start - timedelta(seconds=CANDIDATE_BEFORE_S)
    w1 = end + timedelta(seconds=CANDIDATE_AFTER_S)
    by_icao: dict[str, list[tuple[Any, ...]]] = {}
    for r in rows:
        by_icao.setdefault(r[0], []).append(r)
    out: list[Candidate] = []
    for icao, rs in by_icao.items():
        if icao in blocked:
            continue
        rs.sort(key=lambda r: r[1])
        in_window = [r for r in rs if w0 <= r[1] <= w1 and area.contains(float(r[2]), float(r[3]))]
        if not in_window:
            continue
        last = in_window[-1]
        squawks = {r[5] for r in rs if r[5]}
        callsign = next((r[6] for r in reversed(in_window) if r[6]), None) or \
            next((r[6] for r in reversed(rs) if r[6]), None)
        out.append(Candidate(
            icao24=icao,
            callsign=(callsign or "").strip() or None,
            phase=last[7],
            track_deg=float(last[4]) if last[4] is not None else None,
            on_ground=bool(last[8]),
            squawk_changed_recently=len(squawks) > 1,
            lat=float(last[2]),
            lon=float(last[3]),
        ))
    return out


class PgAttributionRepo:
    def __init__(self, db: Any, feed_ttl_s: float = 300.0, blocked_ttl_s: float = 60.0):
        self.db = db
        self._feed_ttl = feed_ttl_s
        self._blocked_ttl = blocked_ttl_s
        self._feeds: dict[str, tuple[float, FeedContext | None]] = {}
        self._blocked: tuple[float, frozenset[str]] = (0.0, frozenset())
        self._lock = threading.Lock()

    def feed_context(self, feed_id: str) -> FeedContext | None:
        now = time.monotonic()
        with self._lock:
            hit = self._feeds.get(feed_id)
            if hit and now - hit[0] < self._feed_ttl:
                return hit[1]
        row = self.db.fetchone(FEED_SQL, (feed_id,))
        ctx = None
        if row:
            geom = row[4]
            if isinstance(geom, str | bytes):
                geom = json.loads(geom)
            magvar = float(geom.get("magvar_deg", 0.0)) if isinstance(geom, dict) else 0.0
            ctx = FeedContext(row[0], row[1], row[2], row[3], facility_area(row[1], geom, row[5], row[6]), magvar)
        with self._lock:
            self._feeds[feed_id] = (now, ctx)
        return ctx

    def blocked(self) -> frozenset[str]:
        now = time.monotonic()
        with self._lock:
            if now - self._blocked[0] < self._blocked_ttl and self._blocked[0] > 0:
                return self._blocked[1]
        vals = frozenset(r[0] for r in self.db.fetchall(BLOCKED_SQL) if r[0])
        with self._lock:
            self._blocked = (now, vals)
        return vals

    def candidates(self, ctx: FeedContext, start: datetime, end: datetime) -> list[Candidate]:
        if ctx.area is None:
            return []
        bb = ctx.area.bbox()
        if bb is None:
            return []
        rows = self.db.fetchall(CANDIDATES_SQL, {
            "from": start - timedelta(seconds=SQUAWK_LOOKBACK_S),
            "to": end + timedelta(seconds=CANDIDATE_AFTER_S),
            "min_lat": bb[0], "max_lat": bb[1], "min_lon": bb[2], "max_lon": bb[3],
        })
        return build_candidates(rows, ctx.area, start, end, self.blocked())

    def previous(self, feed_id: str, transmission_id: str, start: datetime) -> PreviousTx | None:
        row = self.db.fetchone(PREVIOUS_SQL, {"feed": feed_id, "start": start, "id": transmission_id})
        if not row:
            return None
        return PreviousTx(row[0], row[1], row[2], tuple(row[3] or ()), row[4],
                          float(row[5]) if row[5] is not None else None)

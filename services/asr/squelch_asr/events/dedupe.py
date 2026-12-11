"""Dedupe keys and incident merging (docs/BUSINESS_LOGIC.md §3.2, docs/BACKEND.md §6).

Two layers keep one real-world incident to one event row:

1. `dedupe_key = f"{type}:{icao24 or feed_id}:{bucket}"` with 120 s buckets. The key is UNIQUE in
   `event`, so replaying the same transcripts (same transmission start times) always lands on the
   same row: `INSERT ... ON CONFLICT (dedupe_key) DO NOTHING`.
2. A sliding merge: before inserting, the store looks for an open event about the same subject
   whose last signal is within the window (120 s for the same type; the longer incident window
   for the incident family). A match absorbs the candidate (its transmissions are linked) instead
   of opening a second row. This removes the bucket-edge duplicate (t=119 s vs t=121 s) and joins
   a Mayday, its 7700 squawk and the controller's "roger mayday" into one event.
"""

from __future__ import annotations

from dataclasses import dataclass
from datetime import UTC, datetime, timedelta

from .models import INCIDENT_FAMILY, PRIORITY, EventType

DEDUPE_WINDOW = timedelta(seconds=120)


def bucket_start(ts: datetime, window: timedelta = DEDUPE_WINDOW) -> datetime:
    epoch = int(ts.astimezone(UTC).timestamp())
    w = int(window.total_seconds())
    return datetime.fromtimestamp(epoch - epoch % w, tz=UTC)


def dedupe_key(event_type: EventType, subject: str, detected_at: datetime) -> str:
    b = bucket_start(detected_at).strftime("%Y-%m-%dT%H:%M:%SZ")
    return f"{event_type.value}:{subject}:{b}"


def mergeable(existing: EventType, new: EventType) -> bool:
    """Can a candidate of type `new` join an open event of type `existing`?"""
    return existing is new or (existing in INCIDENT_FAMILY and new in INCIDENT_FAMILY)


def merge_window(existing: EventType, new: EventType, incident_window: timedelta) -> timedelta:
    if existing is new and existing not in INCIDENT_FAMILY:
        return DEDUPE_WINDOW
    return max(DEDUPE_WINDOW, incident_window)


def outranks(a: EventType, b: EventType) -> bool:
    """True when `a` should name an incident over `b`."""
    return PRIORITY.index(a) < PRIORITY.index(b)


# ---------- merge target selection (shared by the Postgres store and test fakes) ----------

OPEN_STATUSES = ("candidate", "confirmed", "published")


@dataclass(frozen=True, slots=True)
class OpenEvent:
    """The fields of an open event row the merge decision needs."""

    id: str
    type: EventType
    status: str
    icao24: str | None
    callsign: str | None
    feed_id: str | None
    last_signal_at: datetime


def _conflict(a: str | None, b: str | None) -> bool:
    return a is not None and b is not None and a != b


def choose_merge_target(
    rows: list[OpenEvent],
    *,
    event_type: EventType,
    icao24: str | None,
    callsign: str | None,
    feed_id: str | None,
    at: datetime,
    incident_window: timedelta,
) -> OpenEvent | None:
    """The open event this candidate belongs to, or None to create a new one.

    - Same aircraft (icao24 or callsign) and a mergeable type, last signal within the window.
    - Otherwise the same type on the same feed within 120 s, when no known aircraft differs
      (e.g. an ATC "stop stop stop" with no callsign joins the incursion event already open).
    Most recent signal wins.
    """
    best: OpenEvent | None = None
    for r in rows:
        if r.status not in OPEN_STATUSES:
            continue
        gap = abs(at - r.last_signal_at)
        if _conflict(r.icao24, icao24) or _conflict(r.callsign, callsign):
            continue
        same_aircraft = (icao24 is not None and r.icao24 == icao24) or (
            callsign is not None and r.callsign == callsign
        )
        ok = False
        if same_aircraft and mergeable(r.type, event_type):
            ok = gap <= merge_window(r.type, event_type, incident_window)
        elif r.type is event_type and feed_id is not None and r.feed_id == feed_id:
            ok = gap <= DEDUPE_WINDOW
        if ok and (best is None or r.last_signal_at > best.last_signal_at):
            best = r
    return best

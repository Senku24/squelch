"""Value types shared by the event worker stages.

Everything here is plain data: no I/O, so rules, dedupe and the classifier can be unit tested
without Kafka or Postgres.
"""

from __future__ import annotations

import enum
from dataclasses import dataclass, field
from datetime import datetime
from typing import Any


class EventType(str, enum.Enum):
    """The `Event.type` enum from contracts/openapi.yaml."""

    EMERGENCY = "emergency"
    HIJACK = "hijack"
    RADIO_FAILURE = "radio_failure"
    GO_AROUND = "go_around"
    BIRD_STRIKE = "bird_strike"
    RUNWAY_INCURSION = "runway_incursion"
    MEDICAL = "medical"
    DIVERSION = "diversion"
    TFR = "tfr"
    LASER = "laser"
    BANTER = "banter"


class Severity(str, enum.Enum):
    LOW = "low"
    MEDIUM = "medium"
    HIGH = "high"

    @property
    def rank(self) -> int:
        return {"low": 1, "medium": 2, "high": 3}[self.value]


# docs/BUSINESS_LOGIC.md §3.1. The rule table is authoritative for severity: the LLM may confirm or
# reject a candidate and write its text, but never lowers a severity (so high always gets review).
SEVERITY: dict[EventType, Severity] = {
    EventType.EMERGENCY: Severity.HIGH,
    EventType.HIJACK: Severity.HIGH,
    EventType.RADIO_FAILURE: Severity.MEDIUM,
    EventType.GO_AROUND: Severity.MEDIUM,
    EventType.BIRD_STRIKE: Severity.HIGH,
    EventType.RUNWAY_INCURSION: Severity.HIGH,
    EventType.MEDICAL: Severity.MEDIUM,
    EventType.DIVERSION: Severity.MEDIUM,
    EventType.TFR: Severity.MEDIUM,
    EventType.LASER: Severity.MEDIUM,
    EventType.BANTER: Severity.LOW,
}

# When one signal matches several rules, the highest-priority type names the event. A declared
# emergency ("mayday") names the incident; the cause (bird strike, medical) goes in the title.
PRIORITY: list[EventType] = [
    EventType.HIJACK,
    EventType.EMERGENCY,
    EventType.RUNWAY_INCURSION,
    EventType.BIRD_STRIKE,
    EventType.MEDICAL,
    EventType.RADIO_FAILURE,
    EventType.GO_AROUND,
    EventType.DIVERSION,
    EventType.LASER,
    EventType.TFR,
    EventType.BANTER,
]

# Types that describe one aircraft's incident. Within the incident window, a candidate of any of
# these for the same aircraft joins the open event instead of opening a second one (a Mayday,
# its 7700 squawk, the bird strike and the diversion are one story).
INCIDENT_FAMILY: frozenset[EventType] = frozenset(
    {
        EventType.EMERGENCY,
        EventType.HIJACK,
        EventType.BIRD_STRIKE,
        EventType.MEDICAL,
        EventType.RADIO_FAILURE,
        EventType.DIVERSION,
    }
)


# Never published or pushed without a human: high severity, plus hijack explicitly (§3.1, §3.3).
def requires_review(event_type: EventType, severity: Severity) -> bool:
    return severity is Severity.HIGH or event_type is EventType.HIJACK


@dataclass(frozen=True, slots=True)
class Word:
    w: str
    t0_ms: int
    t1_ms: int
    conf: float | None = None


@dataclass(frozen=True, slots=True)
class TranscriptMsg:
    """`transcripts` topic payload (contracts/schemas/topics.schema.json)."""

    transmission_id: str
    feed_id: str
    text: str
    speaker_role: str = "unknown"
    callsigns: tuple[str, ...] = ()
    confidence: float = 0.0
    model_version: str = ""
    rank: int = 0
    speaker_label: str | None = None

    @classmethod
    def from_payload(cls, p: dict[str, Any]) -> TranscriptMsg:
        return cls(
            transmission_id=str(p["transmission_id"]),
            feed_id=str(p["feed_id"]),
            text=str(p.get("text") or ""),
            speaker_role=str(p.get("speaker_role") or "unknown"),
            callsigns=tuple(str(c) for c in (p.get("callsigns") or [])),
            confidence=float(p.get("confidence") or 0.0),
            model_version=str(p.get("model_version") or ""),
            rank=int(p.get("rank") or 0),
            speaker_label=p.get("speaker_label"),
        )


@dataclass(frozen=True, slots=True)
class AttributionMsg:
    """`attributions` topic payload. `icao24` is None when the attributor is unsure."""

    transmission_id: str
    feed_id: str
    icao24: str | None
    score: float
    margin: float | None = None
    model_version: str = ""

    @classmethod
    def from_payload(cls, p: dict[str, Any]) -> AttributionMsg:
        icao = p.get("icao24")
        return cls(
            transmission_id=str(p["transmission_id"]),
            feed_id=str(p["feed_id"]),
            icao24=str(icao).lower() if icao else None,
            score=float(p.get("score") or 0.0),
            margin=float(p["margin"]) if p.get("margin") is not None else None,
            model_version=str(p.get("model_version") or ""),
        )


@dataclass(frozen=True, slots=True)
class PositionMsg:
    """`positions.fused` payload. Blocked aircraft are never published on this topic."""

    icao24: str
    ts: datetime
    lat: float
    lon: float
    alt_ft: int | None = None
    gs_kt: float | None = None
    track_deg: float | None = None
    vrate_fpm: int | None = None
    squawk: str | None = None
    callsign: str | None = None
    on_ground: bool = False
    phase: str = "unknown"

    @classmethod
    def from_payload(cls, p: dict[str, Any]) -> PositionMsg:
        from .text import normalize_callsign, parse_ts

        def opt_int(v: Any) -> int | None:
            return int(v) if v is not None else None

        def opt_float(v: Any) -> float | None:
            return float(v) if v is not None else None

        cs = p.get("callsign")
        return cls(
            icao24=str(p["icao24"]).lower(),
            ts=parse_ts(p["ts"]),
            lat=float(p["lat"]),
            lon=float(p["lon"]),
            alt_ft=opt_int(p.get("alt_ft")),
            gs_kt=opt_float(p.get("gs_kt")),
            track_deg=opt_float(p.get("track_deg")),
            vrate_fpm=opt_int(p.get("vrate_fpm")),
            squawk=str(p["squawk"]) if p.get("squawk") else None,
            callsign=normalize_callsign(cs) if cs else None,
            on_ground=bool(p.get("on_ground")),
            phase=str(p.get("phase") or "unknown"),
        )


@dataclass(frozen=True, slots=True)
class RuleHit:
    """One rule that matched one signal."""

    type: EventType
    rule: str  # stable rule id, e.g. "phrase:mayday", "squawk:7700"
    confidence: float  # rules-only confidence, used when no LLM is configured
    quote: str | None = None  # the matched words in context, for the card balloon


@dataclass(slots=True)
class Candidate:
    """A rule-stage candidate before it is written to the database."""

    type: EventType
    severity: Severity
    detected_at: datetime
    feed_id: str | None
    icao24: str | None
    callsign: str | None
    transmission_ids: list[str] = field(default_factory=list)
    rules: list[str] = field(default_factory=list)
    confidence: float = 0.0
    quote: str | None = None
    signal_from: datetime | None = None  # start of the first linked transmission
    signal_to: datetime | None = None  # end of the last linked transmission
    lat: float | None = None
    lon: float | None = None
    trace_id: str | None = None

    @property
    def subject(self) -> str:
        """`icao24 or feed_id` from the dedupe formula in docs/BUSINESS_LOGIC.md §3.2."""
        return self.icao24 or self.feed_id or (f"cs-{self.callsign}" if self.callsign else "unknown")


@dataclass(frozen=True, slots=True)
class Classification:
    """Output of an `EventClassifier` for one candidate."""

    is_event: bool
    confidence: float
    title: str
    summary: str
    quote: str | None
    classifier: str  # "llm:<model>" or "rules"
    proposed_type: str | None = None
    proposed_severity: str | None = None
    humour_score: float | None = None
    reason: str | None = None

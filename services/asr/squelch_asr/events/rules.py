"""Rule stage: cheap, deterministic triggers over transcripts and fused positions.

docs/BUSINESS_LOGIC.md §3.1 is the table this implements. Rules only produce *candidates*; the
classifier stage confirms or rejects them, and high severity always waits for a reviewer.
"""

from __future__ import annotations

import math
import re
from collections import deque
from collections.abc import Callable
from dataclasses import dataclass, field
from datetime import datetime, timedelta

from .models import PRIORITY, EventType, PositionMsg, RuleHit
from .text import normalize, quote_around


@dataclass(frozen=True, slots=True)
class PhraseRule:
    type: EventType
    rule: str
    pattern: re.Pattern[str]
    confidence: float
    needs_runway_conflict: bool = False


def _p(rx: str) -> re.Pattern[str]:
    return re.compile(rx)


# Patterns run on `text.normalize()` output: lowercase, no punctuation, single spaces.
PHRASE_RULES: tuple[PhraseRule, ...] = (
    PhraseRule(EventType.EMERGENCY, "phrase:mayday", _p(r"\bmayday\b"), 0.9),
    PhraseRule(EventType.EMERGENCY, "phrase:pan_pan", _p(r"\bpan pan\b"), 0.8),
    PhraseRule(
        EventType.BIRD_STRIKE,
        "phrase:bird_strike",
        _p(r"\bbird ?strikes?\b|\b(struck|hit|ingested) (a |some |several |multiple )?birds?\b"),
        0.85,
    ),
    PhraseRule(
        EventType.BIRD_STRIKE,
        "phrase:birds_engine",
        # "birds"/"flock" near "engine", in either order, within ~8 words.
        _p(r"\b(birds|flock)\b(?:\s+\S+){0,8}?\s+engines?\b|\bengines?\b(?:\s+\S+){0,8}?\s+(birds|flock)\b"),
        0.75,
    ),
    PhraseRule(EventType.GO_AROUND, "phrase:go_around", _p(r"\bgo(ing)? around\b"), 0.8),
    PhraseRule(
        EventType.RUNWAY_INCURSION,
        "phrase:stop_stop_stop",
        _p(r"\bstop stop stop\b|\babort abort\b|\bstop immediately\b"),
        0.85,
    ),
    PhraseRule(
        EventType.RUNWAY_INCURSION,
        "phrase:cancel_takeoff",
        _p(r"\bcancel(l?ed)? takeoff clearance\b|\btakeoff clearance (is )?cancel(l?ed)?\b|\babort takeoff\b"),
        0.85,
    ),
    PhraseRule(
        EventType.RUNWAY_INCURSION,
        "phrase:hold_position",
        _p(r"\bhold position\b"),
        0.6,
        needs_runway_conflict=True,
    ),
    PhraseRule(
        EventType.MEDICAL,
        "phrase:medical",
        # "passenger" alone is everyday phraseology; it only counts next to a medical word.
        _p(
            r"\bmedical emergency\b|\bparamedics?\b|\bmedevac\b|\bmedical (assistance|attention|personnel|help)\b"
            r"|\bpassengers?\b(?:\s+\S+){0,6}?\s+(sick|ill|unconscious|unresponsive|cardiac|heart attack|seizure|not breathing|medical)\b"
            r"|\b(sick|ill|unconscious|unresponsive) passengers?\b"
        ),
        0.8,
    ),
    PhraseRule(EventType.DIVERSION, "phrase:divert", _p(r"\bdivert(ing|ed)?\b|\bdiversion\b"), 0.75),
    PhraseRule(
        EventType.TFR,
        "phrase:tfr",
        _p(
            r"\btfr\b|\btemporary flight restrictions?\b|\bairspace (is )?(now )?closed\b"
            r"|\b(airport|field) (is )?(now )?closed\b"
        ),
        0.7,
    ),
    PhraseRule(EventType.LASER, "phrase:laser", _p(r"\blasers?\b|\blazers?\b|\blased\b"), 0.85),
    PhraseRule(
        EventType.BANTER,
        "phrase:banter",
        # A cheap pre-filter only; banter is confirmed by the LLM humour score (>= 0.8). Without an
        # LLM the rules classifier rejects every banter candidate.
        _p(
            r"\bhappy (birthday|holidays|new year|thanksgiving|halloween)\b|\bmerry christmas\b|\bha ha\b"
            r"|\bhaha\b|\bjoke\b|\bfunny\b|\bbeer\b|\bpizza\b|\bsanta\b|\breindeer\b"
            r"|\bthanks for the (help|show|ride|entertainment)\b|\byou guys rock\b|\bbest (controller|tower)\b"
        ),
        0.0,
    ),
)


def match_transcript(
    text: str, runway_conflict: Callable[[], bool] | None = None
) -> list[RuleHit]:
    """All rule hits for one transcript, one per event type (the most confident rule wins),
    ordered by event priority."""
    norm = normalize(text)
    if not norm:
        return []
    best: dict[EventType, RuleHit] = {}
    for r in PHRASE_RULES:
        m = r.pattern.search(norm)
        if not m:
            continue
        if r.needs_runway_conflict and not (runway_conflict is not None and runway_conflict()):
            continue
        hit = RuleHit(r.type, r.rule, r.confidence, quote_around(text, m.group(0)))
        prev = best.get(r.type)
        if prev is None or hit.confidence > prev.confidence:
            best[r.type] = hit
    return sorted(best.values(), key=lambda h: PRIORITY.index(h.type))


# ---------- positions ----------

SQUAWK_RULES: dict[str, tuple[EventType, float]] = {
    "7700": (EventType.EMERGENCY, 0.85),
    "7500": (EventType.HIJACK, 0.9),
    "7600": (EventType.RADIO_FAILURE, 0.85),
}

GO_AROUND_FLOOR_FT = 1000  # descending below this AGL on final...
GO_AROUND_CLIMB_FT = 500  # ...then climbing more than this...
GO_AROUND_WITHIN = timedelta(seconds=60)  # ...within this long (§3.1)
GO_AROUND_COOLDOWN = timedelta(minutes=10)
TRACK_TTL = timedelta(minutes=15)
TRACK_SPAN = timedelta(minutes=10)


def haversine_km(lat1: float, lon1: float, lat2: float, lon2: float) -> float:
    r = 6371.0
    p1, p2 = math.radians(lat1), math.radians(lat2)
    dp, dl = p2 - p1, math.radians(lon2 - lon1)
    a = math.sin(dp / 2) ** 2 + math.cos(p1) * math.cos(p2) * math.sin(dl / 2) ** 2
    return 2 * r * math.asin(math.sqrt(a))


@dataclass(slots=True)
class Track:
    samples: deque[PositionMsg] = field(default_factory=lambda: deque(maxlen=1200))
    last_squawk: str | None = None
    last_go_around: datetime | None = None
    callsign: str | None = None


ElevationFn = Callable[[float, float], int]


class PositionTracker:
    """Per-aircraft recent history from `positions.fused`, used for squawk and vertical-profile
    rules, runway-conflict checks and the positions summary given to the classifier."""

    def __init__(self, elevation_ft: ElevationFn | None = None) -> None:
        self._tracks: dict[str, Track] = {}
        self._elev = elevation_ft or (lambda _lat, _lon: 0)

    def __len__(self) -> int:
        return len(self._tracks)

    def track(self, icao24: str) -> Track | None:
        return self._tracks.get(icao24)

    def find_by_callsign(self, callsign: str) -> str | None:
        """Context lookup only (positions summary). Never used to set an event's aircraft: a
        misheard callsign must not become a wrong highlight."""
        for icao, t in self._tracks.items():
            if t.callsign == callsign:
                return icao
        return None

    def observe(self, pos: PositionMsg) -> list[RuleHit]:
        t = self._tracks.get(pos.icao24)
        if t is None:
            t = self._tracks[pos.icao24] = Track()
        if t.samples and pos.ts <= t.samples[-1].ts:
            return []  # duplicate or out of order: at-least-once delivery
        t.samples.append(pos)
        if pos.callsign:
            t.callsign = pos.callsign
        while t.samples and pos.ts - t.samples[0].ts > TRACK_SPAN:
            t.samples.popleft()

        hits: list[RuleHit] = []
        sq = pos.squawk
        if sq is not None:
            if sq in SQUAWK_RULES and sq != t.last_squawk:
                et, conf = SQUAWK_RULES[sq]
                hits.append(RuleHit(et, f"squawk:{sq}", conf, None))
            t.last_squawk = sq
        ga = self._go_around(t, pos)
        if ga is not None:
            hits.append(ga)
        return hits

    def _agl(self, p: PositionMsg) -> int | None:
        if p.alt_ft is None:
            return None
        return p.alt_ft - self._elev(p.lat, p.lon)

    def _go_around(self, t: Track, cur: PositionMsg) -> RuleHit | None:
        if cur.on_ground or cur.alt_ft is None:
            return None
        if t.last_go_around is not None and cur.ts - t.last_go_around < GO_AROUND_COOLDOWN:
            return None
        window = [s for s in t.samples if cur.ts - s.ts <= GO_AROUND_WITHIN + timedelta(seconds=60)]
        # The lowest airborne point within the last 60 s that was below the floor.
        low: PositionMsg | None = None
        for s in window:
            if s.on_ground or s.alt_ft is None or cur.ts - s.ts > GO_AROUND_WITHIN:
                continue
            agl = self._agl(s)
            if agl is None or agl >= GO_AROUND_FLOOR_FT:
                continue
            if low is None or s.alt_ft < low.alt_ft:  # type: ignore[operator]
                low = s
        if low is None or low.alt_ft is None:
            return None
        # It must have been descending into that point (a departure climbs from the ground).
        descended = any(
            s.ts < low.ts and not s.on_ground and s.alt_ft is not None and s.alt_ft - low.alt_ft >= 200
            for s in window
        )
        if not descended or any(s.on_ground and s.ts >= low.ts for s in window):
            return None
        if cur.alt_ft - low.alt_ft > GO_AROUND_CLIMB_FT:
            t.last_go_around = cur.ts
            return RuleHit(EventType.GO_AROUND, "profile:go_around", 0.75, None)
        return None

    def runway_conflict(self, lat: float, lon: float, at: datetime, radius_km: float = 5.0) -> bool:
        """Two aircraft on or just above the same runway: one rolling fast (or very low on final)
        within 2 km of another on the ground, near the airport reference point. Approximate (no
        runway geometry yet); used only to qualify "hold position"."""
        recent: list[PositionMsg] = []
        for t in self._tracks.values():
            if not t.samples:
                continue
            s = t.samples[-1]
            if abs((at - s.ts).total_seconds()) > 20:
                continue
            if haversine_km(lat, lon, s.lat, s.lon) <= radius_km:
                recent.append(s)
        fast = [
            s
            for s in recent
            if (s.on_ground and (s.gs_kt or 0) >= 40)
            or (not s.on_ground and (self._agl(s) or 10_000) < 400 and (s.gs_kt or 0) >= 80)
        ]
        for a in fast:
            for b in recent:
                if b.icao24 != a.icao24 and b.on_ground and haversine_km(a.lat, a.lon, b.lat, b.lon) <= 2.0:
                    return True
        return False

    def summary(self, icao24: str, start: datetime, end: datetime) -> str | None:
        """A compact positions summary for the classifier prompt."""
        t = self._tracks.get(icao24)
        if t is None:
            return None
        pts = [s for s in t.samples if start <= s.ts <= end]
        if not pts:
            return None
        return summarize_positions(pts)

    def prune(self, now: datetime) -> None:
        stale = [k for k, t in self._tracks.items() if not t.samples or now - t.samples[-1].ts > TRACK_TTL]
        for k in stale:
            del self._tracks[k]


def summarize_positions(pts: list[PositionMsg]) -> str:
    first, last = pts[0], pts[-1]
    alts = [p.alt_ft for p in pts if p.alt_ft is not None]
    squawks = []
    for p in pts:
        if p.squawk and (not squawks or squawks[-1] != p.squawk):
            squawks.append(p.squawk)
    phases = []
    for p in pts:
        if not phases or phases[-1] != p.phase:
            phases.append(p.phase)
    parts = [
        f"callsign {last.callsign or 'unknown'}",
        f"{len(pts)} samples over {int((last.ts - first.ts).total_seconds())} s",
    ]
    if alts:
        parts.append(f"altitude {alts[0]} -> {alts[-1]} ft (min {min(alts)}, max {max(alts)})")
    if last.gs_kt is not None:
        parts.append(f"ground speed now {round(last.gs_kt)} kt")
    if squawks:
        parts.append("squawk " + " -> ".join(squawks))
    parts.append("phase " + " -> ".join(phases[-6:]))
    parts.append("on ground now" if last.on_ground else "airborne now")
    return "; ".join(parts)

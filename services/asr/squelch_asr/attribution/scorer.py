"""Attribution scoring, exactly per docs/BUSINESS_LOGIC.md §1.3, plus two abstention guards.

    s  = 0.60 if c.callsign == best_callsign exactly
    s += 0.40 * jaro_winkler(c.callsign, best_callsign)   if not exact
    s += 0.15 if phase_matches(feed.kind, c.phase)
    s += 0.10 if c.squawk_changed_recently and transcript mentions "squawk"
    s += 0.15 if transcript mentions runway R and c is aligned with R (track within 20 deg)
              and phase in (final, takeoff)
    highlight iff best >= attr_min (0.75) and best - second >= attr_margin (0.20)

Guards (never show a wrong highlight; recorded in docs/DECISIONS.md):
1. Similar callsign: if another candidate in the window has a confusable callsign (same operator
   and a digit permutation or one-digit difference, or Jaro-Winkler >= attr_similar), abstain.
   Controllers warn "caution, similar callsign" for exactly this case; ASR cannot separate them
   reliably, and the margin alone (0.213 for UAL574 vs UAL547) would narrowly pass.
2. Inheritance (pilot reply without a callsign) is refused when the reply contains a partial
   callsign that points elsewhere or is ambiguous ("Roger, United."), or when the inherited
   aircraft has a confusable neighbour.
Blocked aircraft are never candidates (filtered in SQL and again here).
"""

from __future__ import annotations

from dataclasses import dataclass, field
from datetime import datetime

from .fuzzy import jaro_winkler, levenshtein, norm_callsign
from .geo import angle_diff

PHASES_BY_FEED: dict[str, set[str]] = {
    "ground": {"ground"},
    "clearance": {"ground"},
    "ramp": {"ground"},
    "tower": {"takeoff", "landing", "approach"},  # approach == on final inside the tower radius
    "approach": {"climb", "descent", "approach"},
    "departure": {"climb", "descent", "approach"},
    "center": {"cruise", "climb", "descent"},
}
RUNWAY_PHASES = {"approach", "landing", "takeoff"}  # "final" is approach/landing in fusion's phases


@dataclass(frozen=True)
class Candidate:
    icao24: str
    callsign: str | None
    phase: str | None = None
    track_deg: float | None = None
    on_ground: bool = False
    squawk_changed_recently: bool = False
    lat: float | None = None
    lon: float | None = None


@dataclass(frozen=True)
class AttrContext:
    feed_kind: str
    mentions_squawk: bool = False
    runways: tuple[str, ...] = ()  # e.g. ("28L",)
    magvar_deg: float = 0.0  # magnetic variation (east +): runway numbers are magnetic, ADS-B track is true


@dataclass(frozen=True)
class AttrParams:
    min_score: float = 0.75
    min_margin: float = 0.20
    similar_jw: float = 0.90
    runway_tolerance_deg: float = 20.0
    inherit_window_s: float = 6.0


@dataclass(frozen=True)
class AttrResult:
    icao24: str | None
    score: float
    margin: float | None
    method: str  # callsign | inherited | none
    best_callsign: str | None = None
    reason: str = ""
    scores: dict[str, float] = field(default_factory=dict)


@dataclass(frozen=True)
class PreviousTx:
    """The previous transmission on the same feed (for callsign-less pilot replies)."""

    transmission_id: str
    end_ts: datetime
    speaker_role: str | None
    callsigns: tuple[str, ...]
    icao24: str | None
    score: float | None


def runway_heading(rwy: str) -> float | None:
    digits = "".join(ch for ch in rwy if ch.isdigit())
    if not digits:
        return None
    n = int(digits)
    if not 1 <= n <= 36:
        return None
    return float(n * 10 % 360)


def phase_matches(feed_kind: str, phase: str | None, runway_mentioned: bool = False) -> bool:
    """Ground<->taxi, Tower<->takeoff/landing/final, Approach<->climb/descent. Tower also owns aircraft
    on the ground at a runway: a tower transmission naming a runway ("holding short 1R", "line up and
    wait") matches a ground-phase aircraft."""
    if phase is None:
        return False
    if feed_kind == "tower" and phase == "ground" and runway_mentioned:
        return True
    return phase in PHASES_BY_FEED.get(feed_kind, set())


def aligned(c: Candidate, ctx: AttrContext, tol: float) -> bool:
    if c.track_deg is None or c.phase not in RUNWAY_PHASES:
        return False
    for r in ctx.runways:
        h = runway_heading(r)
        if h is not None and angle_diff((h + ctx.magvar_deg) % 360, c.track_deg) <= tol:
            return True
    return False


def score_candidate(c: Candidate, best_callsign: str, ctx: AttrContext, params: AttrParams = AttrParams()) -> float:
    s = 0.0
    cs = norm_callsign(c.callsign)
    best = norm_callsign(best_callsign)
    if cs and cs == best:
        s += 0.60
    elif cs:
        s += 0.40 * jaro_winkler(cs, best)
    if phase_matches(ctx.feed_kind, c.phase, bool(ctx.runways)):
        s += 0.15
    if c.squawk_changed_recently and ctx.mentions_squawk:
        s += 0.10
    if ctx.runways and aligned(c, ctx, params.runway_tolerance_deg):
        s += 0.15
    return max(0.0, min(1.0, round(s, 6)))


def _split(cs: str) -> tuple[str, str]:
    i = 0
    while i < len(cs) and not cs[i].isdigit():
        i += 1
    return cs[:i], cs[i:]


def confusable(a: str | None, b: str | None, similar_jw: float = 0.90) -> bool:
    """True when two different callsigns are easy to mistake for each other on frequency."""
    x, y = norm_callsign(a), norm_callsign(b)
    if not x or not y or x == y:
        return False
    px, dx = _split(x)
    py, dy = _split(y)
    if px and px == py and dx and dy:
        if sorted(dx) == sorted(dy):  # 574 / 547
            return True
        if len(dx) == len(dy) and levenshtein(dx, dy) <= 1:  # 1123 / 1124
            return True
    return jaro_winkler(x, y) >= similar_jw


def _similar_neighbour(chosen: Candidate, candidates: list[Candidate], params: AttrParams) -> str | None:
    for o in candidates:
        if o.icao24 != chosen.icao24 and confusable(chosen.callsign, o.callsign, params.similar_jw):
            return o.callsign
    return None


def attribute(candidates: list[Candidate], best_callsign: str | None, ctx: AttrContext,
              params: AttrParams = AttrParams(), blocked: frozenset[str] = frozenset()) -> AttrResult:
    cands = [c for c in candidates if c.icao24 not in blocked]
    if not best_callsign:
        return AttrResult(None, 0.0, None, "none", None, "no_callsign")
    if not cands:
        return AttrResult(None, 0.0, None, "none", best_callsign, "no_candidates")
    scored = sorted(((score_candidate(c, best_callsign, ctx, params), c) for c in cands),
                    key=lambda sc: (-sc[0], sc[1].icao24))
    best_s, best_c = scored[0]
    second_s = scored[1][0] if len(scored) > 1 else 0.0
    margin = round(best_s - second_s, 6)
    scores = {c.icao24: s for s, c in scored[:5]}
    if best_s < params.min_score:
        return AttrResult(None, best_s, margin, "none", best_callsign, "below_threshold", scores)
    if margin < params.min_margin:
        return AttrResult(None, best_s, margin, "none", best_callsign, "margin_too_small", scores)
    twin = _similar_neighbour(best_c, cands, params)
    if twin is not None:
        return AttrResult(None, best_s, margin, "none", best_callsign, f"similar_callsign:{twin}", scores)
    return AttrResult(best_c.icao24, best_s, margin, "callsign", best_callsign, "ok", scores)


def inherit(prev: PreviousTx | None, tx_start: datetime, fragments: list[tuple[str, str]],
            candidates: list[Candidate], params: AttrParams = AttrParams(),
            blocked: frozenset[str] = frozenset()) -> AttrResult:
    """§1.3: a pilot transmission with no callsign inherits the previous ATC transmission's aircraft
    only if it ended within 6 s and addressed exactly one aircraft. `fragments` are partial
    callsigns heard in the reply as (kind, value) pairs."""
    if prev is None:
        return AttrResult(None, 0.0, None, "none", None, "no_previous")
    gap = (tx_start - prev.end_ts).total_seconds()
    if prev.speaker_role != "atc" or gap < 0 or gap > params.inherit_window_s:
        return AttrResult(None, 0.0, None, "none", None, "previous_not_eligible")
    distinct = sorted(set(prev.callsigns))
    if len(distinct) != 1 or prev.icao24 is None or prev.icao24 in blocked:
        return AttrResult(None, 0.0, None, "none", None, "previous_not_single")
    addressed = norm_callsign(distinct[0])
    prefix, digits = _split(addressed)
    for kind, value in fragments:
        if kind == "telephony" and value != prefix:
            return AttrResult(None, 0.0, None, "none", addressed, "fragment_mismatch")
        if kind == "digits" and not digits.endswith(value):
            return AttrResult(None, 0.0, None, "none", addressed, "fragment_mismatch")
    chosen = next((c for c in candidates if c.icao24 == prev.icao24), None)
    if chosen is None:
        return AttrResult(None, 0.0, None, "none", addressed, "inherited_not_visible")
    twin = _similar_neighbour(chosen, [c for c in candidates if c.icao24 not in blocked], params)
    if twin is not None:
        return AttrResult(None, float(prev.score or 0.0), None, "none", addressed, f"similar_callsign:{twin}")
    return AttrResult(prev.icao24, float(prev.score or params.min_score), None, "inherited", addressed, "ok")

"""Speaker role (docs/BUSINESS_LOGIC.md §1.2).

    role_score = 0.45*position + 0.30*phrase + 0.25*voice      # each in [-1, 1], + = ATC
    speaker_role = atc if role_score > 0.2, pilot if < -0.2, else unknown

position: controllers start with the addressed callsign ("United 2209, runway 28L, cleared to land");
pilots end with their own ("cleared to land 28L, United 2209") or open by addressing a facility
("San Francisco Tower, United 2209, ...").
phrase: controller vs pilot cue words. In a readback (callsign last) instruction words are the
pilot repeating the clearance, so they count for the pilot.
voice: similarity to the feed's controller voiceprint for the current shift (squelch_asr.voice), 0
when no voiceprint or no audio embedding is available.
"""

from __future__ import annotations

import re
from dataclasses import dataclass

from .normalize.callsigns import Callsign, content_bounds
from .normalize.normalizer import Token

W_POSITION, W_PHRASE, W_VOICE = 0.45, 0.30, 0.25
ATC_THRESHOLD = 0.2

FACILITY_WORDS = {"tower", "ground", "approach", "departure", "center", "centre", "clearance", "delivery",
                  "radio", "ramp", "control", "director", "radar", "unicom", "traffic", "metering"}

# Controller instruction / information cues (FAA JO 7110.65 phraseology)
ATC_CUES = [
    "cleared to land", "cleared for takeoff", "cleared for the option", "cleared ils", "cleared visual",
    "line up and wait", "position and hold", "hold short", "taxi via", "taxi to", "cross runway", "cross",
    "contact", "monitor", "turn left", "turn right", "fly heading", "fly runway heading", "descend and maintain",
    "climb and maintain", "maintain", "expect", "reduce speed", "increase speed", "go around", "squawk",
    "wind", "altimeter", "caution", "traffic", "number two", "number one", "continue", "report", "say altitude",
    "say souls", "roger mayday", "radar contact", "frequency change approved", "remain this frequency",
    "join the", "proceed direct", "cleared direct", "check your push to talk", "hold position",
    "equipment is", "gate", "is open",
]
# Pilot cues
PILOT_CUES = [
    "with you", "request", "ready", "roger", "wilco", "unable", "we're", "we'd like", "we've", "we are",
    "we have", "going around", "holding short", "affirmative", "negative", "looking", "in sight",
    "mayday", "pan pan", "with information", "with kilo", "on the go", "out of", "level at", "descending through",
    "climbing through", "for re-sequencing", "need a minute", "over to", "clear of", "clear at", "ready to taxi",
    "ready for departure", "mile final", "souls", "fuel", "say again for",
]
# Instruction words that a pilot repeats in a readback.
READBACK_CUES = {"cleared to land", "cleared for takeoff", "line up and wait", "hold short", "maintain",
                 "descend and maintain", "climb and maintain", "contact", "monitor", "turn left", "turn right",
                 "continue", "squawk", "reduce speed", "cross", "taxi via", "taxi to", "expect", "join the",
                 "cleared ils", "remain this frequency"}


def _count(text: str, cues: list[str] | set[str]) -> int:
    n = 0
    for cue in cues:
        if re.search(r"(?<![a-z])" + re.escape(cue) + r"(?![a-z])", text):
            n += 1
    return n


def position_feature(tokens: list[Token], calls: list[Callsign]) -> float:
    if not tokens or not calls:
        return 0.0
    lo, hi = content_bounds(tokens)
    first = calls[0]
    last = calls[-1]
    # "<Facility> <facility word>, <callsign>": a pilot calling a facility
    s0 = first.span[0]
    if 0 < s0 - lo <= 4:
        before = tokens[lo:s0]
        if before[-1].low in FACILITY_WORDS and before[-1].brk:
            return -1.0
        if before and all(t.low in ("mayday", "pan", "pan-pan") for t in before):
            return -1.0
    if s0 == lo:
        # "United 574." alone is a pilot acknowledging; "United 574, <instruction>" is a controller.
        if last.span[1] >= hi and len(calls) == 1:
            return -0.5 if hi - lo <= first.span[1] - first.span[0] else 1.0
        return 1.0
    if last.span[1] >= hi:
        return -1.0
    return 0.0


def phrase_feature(tokens: list[Token], calls: list[Callsign]) -> float:
    text = " ".join(t.low for t in tokens)
    text = re.sub(r"[^a-z0-9' ]", " ", text)
    lo, hi = content_bounds(tokens)
    readback = bool(calls) and calls[-1].span[1] >= hi and calls[0].span[0] != lo
    atc = _count(text, ATC_CUES)
    pilot = _count(text, PILOT_CUES)
    if readback:
        rb = _count(text, READBACK_CUES)
        atc = max(0, atc - rb)
        pilot += rb
    elif not calls:
        # Bare instruction words without any callsign are ambiguous (a readback that dropped the callsign).
        atc = max(0, atc - _count(text, READBACK_CUES))
    total = atc + pilot
    if total == 0:
        return 0.0
    return max(-1.0, min(1.0, (atc - pilot) / total))


@dataclass(frozen=True)
class RoleResult:
    role: str
    score: float
    position: float
    phrase: float
    voice: float

    @property
    def text_score(self) -> float:
        """Score from text alone (used to decide whether a transmission may train the voiceprint)."""
        return W_POSITION * self.position + W_PHRASE * self.phrase


def classify(tokens: list[Token], calls: list[Callsign], voice: float = 0.0,
             threshold: float = ATC_THRESHOLD) -> RoleResult:
    pos = position_feature(tokens, calls)
    phr = phrase_feature(tokens, calls)
    v = max(-1.0, min(1.0, voice))
    score = W_POSITION * pos + W_PHRASE * phr + W_VOICE * v
    role = "atc" if score > threshold else "pilot" if score < -threshold else "unknown"
    return RoleResult(role, round(score, 4), pos, phr, v)


def addressed_callsign(role: str, calls: list[Callsign]) -> Callsign | None:
    """The callsign the transmission is about: ATC addresses the first; a pilot names itself last."""
    if not calls:
        return None
    if role == "pilot":
        return calls[-1]
    return calls[0]

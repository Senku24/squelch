"""Callsign extraction from normalised tokens (docs/BUSINESS_LOGIC.md §1.1).

Patterns:
- `<telephony> <digits>[<letter>{0,2}]` -> ICAO designator + flight id ("United 2209" -> UAL2209)
- US tails `N<1-5 alnum>` and Canadian `C-F/C-G` + 3 letters (merged by the normaliser)
- "heavy" / "super" suffix is dropped from the callsign but kept as a flag

Partial callsigns ("Roger, United." or "Seventy four, affirmative.") are returned as fragments:
they never produce a highlight, but they tell attribution that the speaker named *someone*.
"""

from __future__ import annotations

from dataclasses import dataclass

from .normalizer import Token
from .telephony import TelephonyTable
from .vocab import FILLERS, PHONETIC, TRAILING_PLEASANTRIES

DEFAULT_CONF = 0.9


@dataclass(frozen=True)
class Callsign:
    callsign: str
    span: tuple[int, int]  # token index range, inclusive
    confidence: float
    suffix: str | None = None  # "heavy" | "super"
    display: str = ""

    @property
    def heavy(self) -> bool:
        return self.suffix is not None


@dataclass(frozen=True)
class Fragment:
    kind: str  # "telephony" (airline named without a number) | "digits" (number alone at an edge)
    value: str
    span: tuple[int, int]


def _conf(tokens: list[Token]) -> float:
    vals = [t.conf for t in tokens if t.conf is not None]
    return round(min(vals), 3) if vals else DEFAULT_CONF


def content_bounds(tokens: list[Token]) -> tuple[int, int]:
    """Index of the first and last meaningful tokens (skipping fillers and trailing pleasantries)."""
    lo, hi = 0, len(tokens) - 1
    while lo <= hi and tokens[lo].low in FILLERS:
        lo += 1
    while hi >= lo and (tokens[hi].low in TRAILING_PLEASANTRIES or tokens[hi].low in FILLERS):
        hi -= 1
    return lo, hi


class CallsignExtractor:
    def __init__(self, table: TelephonyTable):
        self.table = table

    def extract(self, tokens: list[Token]) -> tuple[list[Callsign], list[Fragment]]:
        calls: list[Callsign] = []
        frags: list[Fragment] = []
        used: set[int] = set()
        n = len(tokens)
        i = 0
        while i < n:
            t = tokens[i]
            if t.kind == "tail":
                cs = t.text.replace("-", "")
                calls.append(Callsign(cs, (i, i), _conf([t]), None, t.text))
                used.add(i)
                i += 1
                continue
            if t.kind != "word":
                i += 1
                continue
            # candidate words for a telephony phrase: stop after a word followed by punctuation
            window: list[str] = []
            for k in range(i, min(i + TelephonyTable.MAX_WORDS, n)):
                if tokens[k].kind != "word":
                    break
                window.append(tokens[k].text)
                if tokens[k].brk:
                    break
            m = self.table.match(window)
            if m is None:
                i += 1
                continue
            airline, nw = m
            j = i + nw
            last_word = tokens[j - 1]
            num = tokens[j] if j < n else None
            if num is not None and not last_word.brk and num.kind == "number" and 1 <= len(num.text) <= 4:
                end = j
                letters = ""
                k = j + 1
                if not num.brk and len(num.text) <= 3:
                    cand: list[Token] = []
                    while k < n and len(cand) < 2 and tokens[k].low in PHONETIC and not tokens[k - 1].brk:
                        cand.append(tokens[k])
                        k += 1
                    # only accept letters that end the callsign (punctuation, end, or heavy/super next)
                    if cand and (cand[-1].brk or k >= n or tokens[k].low in ("heavy", "super")):
                        letters = "".join(PHONETIC[c.low] for c in cand)
                        end = k - 1
                suffix = None
                if end + 1 < n and not tokens[end].brk and tokens[end + 1].low in ("heavy", "super"):
                    suffix = tokens[end + 1].low
                    end += 1
                span_tokens = tokens[i:end + 1]
                cs = airline.icao + num.text + letters
                display = " ".join(x.text for x in tokens[i:j]) + " " + num.text + letters
                calls.append(Callsign(cs, (i, end), _conf(span_tokens), suffix, display))
                used.update(range(i, end + 1))
                i = end + 1
                continue
            # airline named without a flight number: a partial callsign
            frags.append(Fragment("telephony", airline.icao, (i, j - 1)))
            used.update(range(i, j))
            i = j
        # number alone at the start or end of the utterance: probably an abbreviated callsign
        if n:
            lo, hi = content_bounds(tokens)
            for idx in sorted({lo, hi}):
                if 0 <= idx < n and idx not in used:
                    tok = tokens[idx]
                    prev = tokens[idx - 1] if idx > 0 else None
                    # stand-alone: first word, or set off by punctuation ("Roger, 74.") - not "squawk 4521"
                    alone = prev is None or bool(prev.brk) or prev.low in FILLERS
                    if alone and tok.kind == "number" and 2 <= len(tok.text) <= 4:
                        frags.append(Fragment("digits", tok.text, (idx, idx)))
        return calls, frags


def distinct(calls: list[Callsign]) -> list[str]:
    seen: list[str] = []
    for c in calls:
        if c.callsign not in seen:
            seen.append(c.callsign)
    return seen

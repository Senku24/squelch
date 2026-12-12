"""Aviation text normaliser.

Turns ASR words (with timings) into display tokens with merged timings:

    "United twenty-two zero nine, runway two eight left, cleared to land"
      -> United | 2209 | runway | 28L | cleared | to | land

Rules (FAA JO 7110.65 / ICAO Doc 4444 number usage):
- Digit-by-digit groups concatenate: "two two zero nine" -> 2209, "five seventy four" -> 574,
  "fifty four zero two" -> 5402, "nineteen nineteen" -> 1919. "niner", "tree", "fife", "fower".
- Hundreds/thousands are values: "one hundred sixty two" -> 162, "three thousand five hundred" -> 3500,
  "one one thousand" -> 11000.
- "flight level three five zero" -> FL350; "two eight left" -> 28L; "one two zero point five" ->
  120.500 (VHF airband frequencies get three decimals); "November one two three alpha bravo" ->
  N123AB; "Charlie Foxtrot Alpha Bravo Charlie" -> C-FABC.
- Punctuation after a word ends a number group (ASR commas are reliable group boundaries).

The same normaliser runs on reference text when scoring WER, so formatting choices cancel out.
"""

from __future__ import annotations

import re
from dataclasses import dataclass, field

from .vocab import (
    DIGITS,
    GA_TYPES,
    HUNDRED,
    OH_WORDS,
    PHONETIC,
    POINT,
    RUNWAY_SIDES,
    TEENS,
    TENS,
    THOUSAND,
)


@dataclass
class RawWord:
    w: str
    t0_ms: int = 0
    t1_ms: int = 0
    conf: float | None = None


@dataclass
class Token:
    text: str
    t0_ms: int = 0
    t1_ms: int = 0
    conf: float | None = None
    brk: str = ""  # punctuation that followed the token ("," "." "?" ...), "" if none
    kind: str = "word"  # word | number | runway | freq | fl | tail
    src: tuple[int, int] = field(default=(0, 0))  # raw word index range (inclusive)

    @property
    def low(self) -> str:
        return self.text.lower()

    def as_word(self) -> dict:
        d: dict = {"w": self.text, "t0_ms": int(self.t0_ms), "t1_ms": int(self.t1_ms)}
        if self.conf is not None:
            d["conf"] = round(float(self.conf), 3)
        return d


_PUNCT_TRAIL = re.compile(r"^(.*?)([,.;:!?]+)$")
_LEAD = re.compile(r"^[^\w']+")
_TRAIL_JUNK = re.compile(r"[\"')\]]+$")
_DIGITS_ONLY = re.compile(r"^\d+$")
_DIGIT_COMMAS = re.compile(r"^\d{1,3}(,\d{3})+$")
_FREQ_LITERAL = re.compile(r"^(1[1-3]\d)\.(\d{1,3})$")


def _is_numberish(s: str) -> bool:
    w = s.lower().strip(",.;:!?")
    return w in DIGITS or w in TEENS or w in TENS or w.isdigit()


def _min_conf(a: float | None, b: float | None) -> float | None:
    if a is None:
        return b
    if b is None:
        return a
    return min(a, b)


def lex(words: list[RawWord]) -> list[Token]:
    """Split raw words into clean lexical tokens, keeping trailing punctuation as a boundary."""
    out: list[Token] = []
    for idx, rw in enumerate(words):
        raw = rw.w.strip()
        if not raw:
            continue
        pieces: list[str] = []
        for part in raw.split():
            if _DIGIT_COMMAS.match(part.rstrip(",.;:!?")):
                part = part.replace(",", "", part.count(",") - (1 if part.endswith(",") else 0))
            low = part.lower().strip(",.;:!?")
            subs = [x for x in part.split("-") if x]
            if len(subs) > 1 and low != "x-ray" and any(_is_numberish(x) for x in subs):
                pieces.extend(subs)  # twenty-two, 1-2-0 (but keep "re-sequencing")
            else:
                pieces.append(part)
        n = len(pieces)
        span = max(0, rw.t1_ms - rw.t0_ms)
        for k, piece in enumerate(pieces):
            piece = _LEAD.sub("", piece)
            piece = _TRAIL_JUNK.sub("", piece)
            brk = ""
            m = _PUNCT_TRAIL.match(piece)
            if m:
                piece, brk = m.group(1), m.group(2)[0]
                piece = _TRAIL_JUNK.sub("", piece)
            if not piece:
                if brk and out:
                    out[-1].brk = out[-1].brk or brk
                continue
            t0 = rw.t0_ms + span * k // n
            t1 = rw.t0_ms + span * (k + 1) // n
            out.append(Token(piece, t0, t1, rw.conf, brk, "word", (idx, idx)))
    return out


# ---------------------------------------------------------------- numbers

def _num_kind(low: str, after_number: bool) -> tuple[str | None, int | str | None]:
    if low in DIGITS:
        return "D", DIGITS[low]
    if low in OH_WORDS and after_number:
        return "D", 0
    if low in TEENS:
        return "T", TEENS[low]
    if low in TENS:
        return "X", TENS[low]
    if low in HUNDRED:
        return "H", 100
    if low in THOUSAND:
        return "K", 1000
    if low == "and":
        return "A", 0
    if _DIGITS_ONLY.match(low):
        return "N", low
    return None, None


@dataclass
class _Group:
    s: str
    comp: bool
    i0: int
    i1: int


def _parse_number_run(toks: list[Token], i: int) -> tuple[list[_Group], int]:
    """Parse spoken number words starting at toks[i]. Returns groups and the index after the run."""
    groups: list[_Group] = []
    acc: int | None = None  # a composite value can still absorb a smaller part (after hundred/thousand)
    pend_tens = False
    j = i
    n = len(toks)
    while j < n:
        t = toks[j]
        k, v = _num_kind(t.low, j > i)
        if k is None:
            break
        nxt = None
        if j + 1 < n and not t.brk:
            nxt, _ = _num_kind(toks[j + 1].low, True)
        if k == "A":
            if acc is None or nxt not in ("D", "T", "X") or t.brk:
                break
            j += 1
            continue
        if k == "H":
            if not groups or groups[-1].comp or int(groups[-1].s) >= 100:
                break
            val = int(groups[-1].s) * 100
            if acc == 1000 and len(groups) >= 2 and groups[-2].comp:
                groups[-2].s = str(int(groups[-2].s) + val)
                groups.pop()
            else:
                groups[-1] = _Group(str(val), True, groups[-1].i0, j)
            groups[-1].i1 = j
            acc, pend_tens = 100, False
        elif k == "K":
            tail: list[_Group] = []
            while groups and not groups[-1].comp:
                tail.insert(0, groups.pop())
            if not tail:
                break
            val = int("".join(g.s for g in tail)) * 1000
            groups.append(_Group(str(val), True, tail[0].i0, j))
            acc, pend_tens = 1000, False
        elif k == "D":
            assert isinstance(v, int)
            if pend_tens:
                groups[-1].s = str(int(groups[-1].s) + v)
                groups[-1].i1 = j
                pend_tens = False
            elif acc == 1000 and nxt == "H":
                groups.append(_Group(str(v), False, j, j))  # merged by the coming "hundred"
            elif acc == 100 and nxt != "H":
                groups[-1].s = str(int(groups[-1].s) + v)
                groups[-1].i1 = j
                acc = None
            else:
                groups.append(_Group(str(v), False, j, j))
                acc = None
        elif k == "T":
            assert isinstance(v, int)
            if acc is not None:
                groups[-1].s = str(int(groups[-1].s) + v)
                groups[-1].i1 = j
            else:
                groups.append(_Group(str(v), False, j, j))
            acc, pend_tens = None, False
        elif k == "X":
            assert isinstance(v, int)
            if acc is not None:
                groups[-1].s = str(int(groups[-1].s) + v)
                groups[-1].i1 = j
            else:
                groups.append(_Group(str(v), False, j, j))
            acc, pend_tens = None, True
        elif k == "N":
            groups.append(_Group(str(v), False, j, j))
            acc, pend_tens = None, False
        j += 1
        if t.brk:
            break
    return groups, j


def _merge_groups(groups: list[_Group]) -> list[_Group]:
    """Consecutive digit-style groups concatenate; composite values stand alone."""
    out: list[_Group] = []
    for g in groups:
        if out and not out[-1].comp and not g.comp:
            out[-1] = _Group(out[-1].s + g.s, False, out[-1].i0, g.i1)
        else:
            out.append(_Group(g.s, g.comp, g.i0, g.i1))
    return out


def _numbers(toks: list[Token]) -> list[Token]:
    out: list[Token] = []
    i = 0
    while i < len(toks):
        t = toks[i]
        k, _ = _num_kind(t.low, False)
        if k in ("D", "T", "X", "N"):
            groups, j = _parse_number_run(toks, i)
            if groups:
                for g in _merge_groups(groups):
                    first, last = toks[g.i0], toks[g.i1]
                    conf = None
                    for x in toks[g.i0:g.i1 + 1]:
                        conf = _min_conf(conf, x.conf)
                    out.append(Token(g.s, first.t0_ms, last.t1_ms, conf, last.brk, "number",
                                     (first.src[0], last.src[1])))
                # words absorbed by the run but outside any group ("and") carry no text
                if j > i:
                    last_tok = toks[j - 1]
                    if last_tok.brk and out and not out[-1].brk:
                        out[-1].brk = last_tok.brk
                    i = j
                    continue
        out.append(t)
        i += 1
    return out


# ---------------------------------------------------------------- phrases

def _join(tokens: list[Token], text: str, kind: str) -> Token:
    conf = None
    for x in tokens:
        conf = _min_conf(conf, x.conf)
    return Token(text, tokens[0].t0_ms, tokens[-1].t1_ms, conf, tokens[-1].brk, kind,
                 (tokens[0].src[0], tokens[-1].src[1]))


def format_frequency(intpart: str, frac: str) -> str | None:
    """'120', '5' -> '120.500' for VHF airband (118.000-136.990 MHz); None otherwise."""
    if len(intpart) == 3 and 118 <= int(intpart) <= 137 and 1 <= len(frac) <= 3:
        return f"{intpart}.{frac.ljust(3, '0')}"
    return None


def _phrases(toks: list[Token]) -> list[Token]:
    out: list[Token] = []
    i = 0
    n = len(toks)

    def at(k: int) -> Token | None:
        return toks[k] if 0 <= k < n else None

    while i < n:
        t = toks[i]
        a, b = at(i + 1), at(i + 2)
        # 120 point 5 -> 120.500 ; 3 point 5 -> 3.5
        if t.kind == "number" and not t.brk and a and a.low in POINT and not a.brk and b and b.kind == "number" \
                and _DIGITS_ONLY.match(b.text):
            freq = format_frequency(t.text, b.text)
            out.append(_join([t, a, b], freq or f"{t.text}.{b.text}", "freq" if freq else "number"))
            i += 3
            continue
        if t.kind == "word":
            m = _FREQ_LITERAL.match(t.text)
            if m:
                f = format_frequency(m.group(1), m.group(2))
                if f:
                    out.append(Token(f, t.t0_ms, t.t1_ms, t.conf, t.brk, "freq", t.src))
                    i += 1
                    continue
        # flight level 350 -> FL350
        if t.low == "flight" and not t.brk and a and a.low == "level" and not a.brk and b and b.kind == "number" \
                and len(b.text) <= 3:
            out.append(_join([t, a, b], f"FL{b.text.zfill(3)}", "fl"))
            i += 3
            continue
        # 28 left -> 28L
        if t.kind == "number" and not t.brk and len(t.text) <= 2 and 1 <= int(t.text) <= 36 and a \
                and a.low in RUNWAY_SIDES:
            out.append(_join([t, a], f"{int(t.text):02d}{RUNWAY_SIDES[a.low]}" if len(t.text) == 2
                             else f"{int(t.text)}{RUNWAY_SIDES[a.low]}", "runway"))
            i += 2
            continue
        # November 123 alpha bravo -> N123AB (also "Cessna 123 alpha bravo")
        if (t.low == "november" or t.low in GA_TYPES) and not t.brk and a and a.kind == "number" \
                and a.text[0] != "0" and len(a.text) <= 5:
            letters: list[Token] = []
            k = i + 2
            prev = a
            while k < n and not prev.brk and toks[k].low in PHONETIC and len(letters) < 2 \
                    and len(a.text) + len(letters) < 5:
                letters.append(toks[k])
                prev = toks[k]
                k += 1
            tail = "N" + a.text + "".join(PHONETIC[x.low] for x in letters)
            if t.low == "november":
                out.append(_join([t, a, *letters], tail, "tail"))
            else:
                out.append(t)
                out.append(_join([a, *letters], tail, "tail"))
            i = k
            continue
        # Charlie Foxtrot Alpha Bravo Charlie -> C-FABC (Canadian registrations)
        if t.low == "charlie" and not t.brk and a and a.low in ("foxtrot", "golf") and not a.brk:
            seq = [toks[k] for k in range(i + 2, min(i + 5, n))]
            if len(seq) == 3 and all(x.low in PHONETIC for x in seq) and not any(x.brk for x in seq[:-1]):
                out.append(_join([t, a, *seq], "C-" + PHONETIC[a.low] + "".join(PHONETIC[x.low] for x in seq),
                                 "tail"))
                i += 5
                continue
        out.append(t)
        i += 1
    return out


def normalize_words(words: list[RawWord]) -> list[Token]:
    return _phrases(_numbers(lex(words)))


def normalize_text(text: str) -> list[Token]:
    return normalize_words([RawWord(w) for w in text.split()])


def tokens_text(tokens: list[Token]) -> str:
    return " ".join(t.text + t.brk for t in tokens).strip()


def canonical(text: str) -> list[str]:
    """Lowercase normalised words without punctuation, for WER scoring."""
    return [t.text.lower() for t in normalize_text(text)]

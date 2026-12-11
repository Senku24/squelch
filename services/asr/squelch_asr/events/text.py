"""Text helpers: transcript normalisation, timestamps, callsigns and card-safe strings."""

from __future__ import annotations

import re
from datetime import UTC, datetime

_PUNCT = re.compile(r"[^a-z0-9\s]+")
_SPACES = re.compile(r"\s+")


def normalize(text: str) -> str:
    """Lowercase, strip punctuation, collapse whitespace, and join split words ASR often produces
    ("may day" -> "mayday", "pan-pan" -> "pan pan")."""
    t = text.lower().replace("-", " ")
    t = _PUNCT.sub(" ", t)
    t = _SPACES.sub(" ", t).strip()
    t = re.sub(r"\bmay day\b", "mayday", t)
    t = re.sub(r"\bpanpan\b|\bpan pan\b|\bpon pon\b", "pan pan", t)
    t = re.sub(r"\btake off\b", "takeoff", t)
    return t


def parse_ts(v: str | datetime) -> datetime:
    if isinstance(v, datetime):
        return v if v.tzinfo else v.replace(tzinfo=UTC)
    s = str(v)
    if s.endswith("Z"):
        s = s[:-1] + "+00:00"
    dt = datetime.fromisoformat(s)
    return dt if dt.tzinfo else dt.replace(tzinfo=UTC)


def iso(dt: datetime | None) -> str | None:
    """RFC 3339 UTC with milliseconds, matching the contracts' examples."""
    if dt is None:
        return None
    dt = dt.astimezone(UTC)
    return dt.strftime("%Y-%m-%dT%H:%M:%S.") + f"{dt.microsecond // 1000:03d}Z"


_CS = re.compile(r"[^A-Z0-9]")


def normalize_callsign(cs: str) -> str | None:
    c = _CS.sub("", cs.upper())
    return c or None


_CS_SPLIT = re.compile(r"^([A-Z]{3})(\d[0-9A-Z]*)$")


def display_callsign(cs: str | None) -> str | None:
    """ "DAL1123" -> "DAL 1123" (airline flights). Tail-number callsigns are shown as broadcast;
    they are public on frequency and never joined with owner identity."""
    if not cs:
        return None
    m = _CS_SPLIT.match(cs)
    return f"{m.group(1)} {m.group(2)}" if m else cs


def clip(text: str, limit: int) -> str:
    """Trim to `limit` characters at a word boundary, without an ellipsis glyph that could push it
    over the database CHECK."""
    text = _SPACES.sub(" ", text).strip()
    if len(text) <= limit:
        return text
    cut = text[:limit]
    if " " in cut[limit // 2 :]:
        cut = cut[: cut.rfind(" ")]
    return cut.rstrip(" ,;:-")


def card_safe(text: str, limit: int) -> str:
    """Plain, factual card copy: no exclamation marks, no shouting, bounded length (§3.2)."""
    t = text.replace("!", ".").replace("..", ".")
    t = _SPACES.sub(" ", t).strip().strip('"').strip()
    return clip(t, limit)


def quote_around(text: str, needle_norm: str, limit: int = 90) -> str:
    """A short quote from the original (not normalised) transcript text around the first word of
    `needle_norm`; falls back to the start of the text."""
    words = text.split()
    first = needle_norm.split()[0] if needle_norm else ""
    idx = 0
    for i, w in enumerate(words):
        if normalize(w).startswith(first):
            idx = i
            break
    start = max(0, idx - 3)
    q = " ".join(words[start:])
    q = clip(q, limit)
    q = q[0].upper() + q[1:] if q else q
    return q.rstrip(" ,;")

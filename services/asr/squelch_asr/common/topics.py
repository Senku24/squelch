"""Topic names and payload checks (contracts/events.md, contracts/schemas/topics.schema.json).

`validate(topic, payload)` checks required fields, `schema_version` and simple enum/type rules
for the topics the Python workers touch. It is deliberately dependency-free; the contract tests in
packages/contracts validate the examples with a full JSON Schema validator.
"""

from __future__ import annotations

import re
from typing import Any

TRANSMISSIONS_CLOSED = "transmissions.closed"
TRANSCRIPTS_PARTIAL = "transcripts.partial"
TRANSCRIPTS = "transcripts"
ATTRIBUTIONS = "attributions"
POSITIONS_FUSED = "positions.fused"
EVENTS_CANDIDATE = "events.candidate"

SCHEMA_VERSION = 1

_ICAO24 = re.compile(r"^[0-9a-f]{6}$")
_ROLES = {"atc", "pilot", "unknown"}

_REQUIRED: dict[str, tuple[str, ...]] = {
    TRANSMISSIONS_CLOSED: ("schema_version", "transmission_id", "feed_id", "start_ts", "end_ts", "audio_uri", "source"),
    TRANSCRIPTS_PARTIAL: ("schema_version", "transmission_id", "feed_id", "words", "model_version"),
    TRANSCRIPTS: ("schema_version", "transmission_id", "feed_id", "text", "words", "speaker_role", "callsigns",
                  "confidence", "model_version", "rank"),
    ATTRIBUTIONS: ("schema_version", "transmission_id", "feed_id", "icao24", "score", "model_version"),
    EVENTS_CANDIDATE: ("schema_version", "dedupe_key", "type", "severity", "detected_at"),
}


class PayloadError(ValueError):
    pass


def _check_words(words: Any) -> None:
    if not isinstance(words, list):
        raise PayloadError("words must be a list")
    for w in words:
        if not isinstance(w, dict) or not isinstance(w.get("w"), str):
            raise PayloadError("word needs a string 'w'")
        for k in ("t0_ms", "t1_ms"):
            if not isinstance(w.get(k), int) or isinstance(w.get(k), bool):
                raise PayloadError(f"word {k} must be an integer")


def validate(topic: str, payload: dict[str, Any]) -> dict[str, Any]:
    req = _REQUIRED.get(topic)
    if req is None:
        return payload
    missing = [k for k in req if k not in payload]
    if missing:
        raise PayloadError(f"{topic}: missing {', '.join(missing)}")
    if payload.get("schema_version") != SCHEMA_VERSION:
        raise PayloadError(f"{topic}: unsupported schema_version {payload.get('schema_version')!r}")
    if topic == TRANSMISSIONS_CLOSED and payload["source"] not in ("live", "backfill"):
        raise PayloadError("source must be live or backfill")
    if topic in (TRANSCRIPTS_PARTIAL, TRANSCRIPTS):
        _check_words(payload["words"])
    if topic == TRANSCRIPTS:
        if payload["speaker_role"] not in _ROLES:
            raise PayloadError("bad speaker_role")
        if not isinstance(payload["callsigns"], list):
            raise PayloadError("callsigns must be a list")
    if topic == ATTRIBUTIONS:
        icao = payload["icao24"]
        if icao is not None and not _ICAO24.match(str(icao)):
            raise PayloadError("icao24 must be 6 lowercase hex chars or null")
        if not 0.0 <= float(payload["score"]) <= 1.0:
            raise PayloadError("score out of [0,1]")
    return payload

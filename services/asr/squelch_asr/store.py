"""Transcript and attribution writes. Rows are immutable per (transmission_id, model_version):
re-processing a message (at-least-once delivery) leaves the first row untouched."""

from __future__ import annotations

import json
from dataclasses import dataclass, field
from typing import Any, Protocol


@dataclass
class TranscriptRow:
    transmission_id: str
    model_version: str
    model_rank: int
    text: str
    words: list[dict[str, Any]]
    speaker_role: str
    callsigns: list[str]
    confidence: float


@dataclass
class AttributionRow:
    transmission_id: str
    model_version: str
    icao24: str | None
    score: float
    margin: float | None
    method: str


class Store(Protocol):
    def upsert_transcript(self, row: TranscriptRow) -> bool: ...

    def upsert_attribution(self, row: AttributionRow) -> bool: ...


class PgStore:
    def __init__(self, db: Any):
        self.db = db

    def upsert_transcript(self, row: TranscriptRow) -> bool:
        n = self.db.execute(
            """INSERT INTO transcript (transmission_id, model_version, model_rank, text, words, speaker_role,
                                       callsigns, confidence)
               VALUES (%s, %s, %s, %s, %s::jsonb, %s::speaker_role, %s, %s)
               ON CONFLICT (transmission_id, model_version) DO NOTHING""",
            (row.transmission_id, row.model_version, row.model_rank, row.text, json.dumps(row.words),
             row.speaker_role, row.callsigns, row.confidence),
        )
        return n > 0

    def upsert_attribution(self, row: AttributionRow) -> bool:
        n = self.db.execute(
            """INSERT INTO attribution (transmission_id, model_version, icao24, score, margin, method)
               VALUES (%s, %s, %s, %s, %s, %s)
               ON CONFLICT (transmission_id, model_version) DO NOTHING""",
            (row.transmission_id, row.model_version, row.icao24, row.score, row.margin, row.method),
        )
        return n > 0


@dataclass
class MemoryStore:
    transcripts: dict[tuple[str, str], TranscriptRow] = field(default_factory=dict)
    attributions: dict[tuple[str, str], AttributionRow] = field(default_factory=dict)
    fail: bool = False

    def upsert_transcript(self, row: TranscriptRow) -> bool:
        if self.fail:
            raise ConnectionError("postgres down")
        key = (row.transmission_id, row.model_version)
        if key in self.transcripts:
            return False
        self.transcripts[key] = row
        return True

    def upsert_attribution(self, row: AttributionRow) -> bool:
        if self.fail:
            raise ConnectionError("postgres down")
        key = (row.transmission_id, row.model_version)
        if key in self.attributions:
            return False
        self.attributions[key] = row
        return True

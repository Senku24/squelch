"""Deterministic test engine: returns a configured text for a transmission id or audio URI.

Words get even timings across the transmission (or 300 ms each), split into segments at sentence
punctuation so the streaming path emits several partial captions.
"""

from __future__ import annotations

import json
from collections.abc import Callable, Iterator
from pathlib import Path

from . import AsrSegment, AsrWord, Request

Lookup = dict[str, str] | Callable[[Request], str | None]


class FakeEngine:
    name = "fake"

    def __init__(self, transcripts: Lookup, *, word_s: float = 0.3, prob: float = 0.95,
                 fail_ids: set[str] | None = None):
        self._lookup = transcripts
        self.word_s = word_s
        self.prob = prob
        self.fail_ids = fail_ids or set()
        self.calls: list[str] = []

    @classmethod
    def from_file(cls, path: str) -> FakeEngine:
        return cls(json.loads(Path(path).read_text()))

    def ready(self) -> bool:
        return True

    def _text(self, req: Request) -> str:
        if callable(self._lookup):
            return self._lookup(req) or ""
        return self._lookup.get(req.transmission_id) or self._lookup.get(req.audio_uri) or ""

    def transcribe(self, req: Request) -> Iterator[AsrSegment]:
        self.calls.append(req.transmission_id)
        if req.transmission_id in self.fail_ids:
            raise RuntimeError("engine failure (test)")
        words = self._text(req).split()
        if not words:
            return
        step = self.word_s
        if req.duration_s > 0:
            step = min(self.word_s, req.duration_s / len(words))
        seg: list[AsrWord] = []
        for i, w in enumerate(words):
            seg.append(AsrWord(w, round(i * step, 3), round((i + 1) * step, 3), self.prob))
            if w.endswith((".", "?", "!")) or i == len(words) - 1:
                yield AsrSegment(seg, " ".join(x.w for x in seg), -0.1, 0.01)
                seg = []

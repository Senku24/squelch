"""ASR engines behind one interface: faster-whisper in production, a deterministic engine in tests."""

from __future__ import annotations

from collections.abc import Iterator
from dataclasses import dataclass, field
from typing import Any, Protocol


@dataclass(frozen=True)
class AsrWord:
    w: str
    start_s: float
    end_s: float
    prob: float | None = None


@dataclass(frozen=True)
class AsrSegment:
    words: list[AsrWord]
    text: str = ""
    avg_logprob: float | None = None
    no_speech_prob: float | None = None


@dataclass
class Request:
    transmission_id: str
    audio_uri: str
    pcm: Any = None  # numpy float32 at 16 kHz, None for engines that do not need audio
    duration_s: float = 0.0
    extra: dict[str, Any] = field(default_factory=dict)


class Engine(Protocol):
    name: str

    def transcribe(self, req: Request) -> Iterator[AsrSegment]:
        """Yield segments as soon as each is decoded (lets captions start before the end)."""
        ...

    def ready(self) -> bool: ...


def build_engine(kind: str, model: str, *, beam_size: int, device: str, compute_type: str, model_dir: str,
                 language: str, initial_prompt: str | None, fake_transcripts: str | None = None) -> Engine:
    if kind == "fake":
        from .fake import FakeEngine

        return FakeEngine.from_file(fake_transcripts) if fake_transcripts else FakeEngine({})
    if kind == "faster-whisper":
        from .whisper import FasterWhisperEngine

        return FasterWhisperEngine(model, beam_size=beam_size, device=device, compute_type=compute_type,
                                   model_dir=model_dir, language=language, initial_prompt=initial_prompt)
    raise ValueError(f"unknown ASR engine {kind!r} (faster-whisper | fake)")

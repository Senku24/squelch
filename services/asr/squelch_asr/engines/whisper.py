"""faster-whisper (CTranslate2) engine.

Device "auto": CUDA (float16) when a GPU is visible, else CPU int8. Streaming profile: small model,
beam 1, no VAD (ingest already segments by carrier + VAD), no conditioning on previous text, word
timestamps on; it yields each segment as soon as it is decoded so the first caption goes out early.
"""

from __future__ import annotations

import logging
import threading
from collections.abc import Iterator
from typing import Any

from . import AsrSegment, AsrWord, Request

log = logging.getLogger("squelch.asr.whisper")

ATC_PROMPT = (
    "Air traffic control radio. United 2209, runway 28 left, cleared to land, wind 280 at 12. "
    "Southwest 1919, contact NorCal approach 135.65. Skywest 5402, climb and maintain flight level 350, "
    "squawk 4521. November 123AB, taxi via Alpha, hold short of runway 1 right."
)


def resolve_device(device: str, compute_type: str) -> tuple[str, str]:
    dev = device
    if device == "auto":
        dev = "cpu"
        try:
            import ctranslate2

            if ctranslate2.get_cuda_device_count() > 0:
                dev = "cuda"
        except Exception:
            dev = "cpu"
    ct = compute_type
    if compute_type == "auto":
        ct = "float16" if dev == "cuda" else "int8"
    return dev, ct


class FasterWhisperEngine:
    def __init__(self, model: str, *, beam_size: int = 1, device: str = "auto", compute_type: str = "auto",
                 model_dir: str = "", language: str = "en", initial_prompt: str | None = None,
                 cpu_threads: int = 0):
        from faster_whisper import WhisperModel  # lazy: heavy import

        self.name = f"faster-whisper:{model}"
        self.beam_size = beam_size
        self.language = language or None
        self.initial_prompt = initial_prompt
        dev, ct = resolve_device(device, compute_type)
        log.info("loading ASR model", extra={"model": model, "device": dev, "compute_type": ct})
        self._model: Any = WhisperModel(model, device=dev, compute_type=ct, download_root=model_dir or None,
                                        cpu_threads=cpu_threads)
        self._lock = threading.Lock()  # one decode at a time per model instance
        self._ready = True

    def ready(self) -> bool:
        return self._ready

    def transcribe(self, req: Request) -> Iterator[AsrSegment]:
        if req.pcm is None or len(req.pcm) == 0:
            return
        with self._lock:
            segments, _info = self._model.transcribe(
                req.pcm,
                language=self.language,
                beam_size=self.beam_size,
                best_of=1 if self.beam_size == 1 else 5,
                temperature=0.0,
                vad_filter=False,
                word_timestamps=True,
                condition_on_previous_text=False,
                initial_prompt=self.initial_prompt,
                without_timestamps=False,
            )
            for s in segments:  # generator: decoding happens while we iterate
                words = [AsrWord(w.word.strip(), float(w.start), float(w.end), float(w.probability))
                         for w in (s.words or []) if w.word.strip()]
                yield AsrSegment(words, s.text.strip(), float(s.avg_logprob), float(s.no_speech_prob))

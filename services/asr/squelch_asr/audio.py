"""Decode Ogg Opus (ingest's transmission objects) to 16 kHz mono float32 with ffmpeg."""

from __future__ import annotations

import shutil
import subprocess
from typing import Any

SAMPLE_RATE = 16000


class DecodeError(RuntimeError):
    pass


def ffmpeg_available() -> bool:
    return shutil.which("ffmpeg") is not None


def decode(data: bytes, sample_rate: int = SAMPLE_RATE, timeout_s: float = 20.0) -> Any:
    """Return a numpy float32 array in [-1, 1]."""
    import numpy as np  # lazy

    if not data:
        raise DecodeError("empty audio object")
    try:
        proc = subprocess.run(
            ["ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error", "-i", "pipe:0",
             "-f", "f32le", "-acodec", "pcm_f32le", "-ac", "1", "-ar", str(sample_rate), "pipe:1"],
            input=data, capture_output=True, timeout=timeout_s, check=False,
        )
    except FileNotFoundError as e:
        raise DecodeError("ffmpeg not installed") from e
    except subprocess.TimeoutExpired as e:
        raise DecodeError("ffmpeg timed out") from e
    if proc.returncode != 0:
        raise DecodeError(f"ffmpeg failed: {proc.stderr.decode(errors='replace')[:300]}")
    return np.frombuffer(proc.stdout, dtype=np.float32).copy()

"""Controller voice feature (docs/BUSINESS_LOGIC.md §1.2: "the controller's voice dominates a feed
during a shift. Cache embeddings per feed for 8 h").

Embedding: a light MFCC statistics vector (mean + std of 20 MFCCs and their deltas, 80 dims) in
numpy. No model download, ~1 ms per second of audio. Good enough to separate one dominant voice
from many others on a channel; it is one weighted feature, never the only signal.

The cache keeps one running-mean voiceprint per (feed, 8 h shift) **in memory only**: voiceprints
are biometric-like data about controllers, so they are never stored (PIPEDA / UK GDPR).
Everything degrades to a 0 voice feature: numpy missing, audio too short, or no voiceprint yet.
"""

from __future__ import annotations

import math
import threading
import time
from collections import OrderedDict
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any

try:
    import numpy as np
except Exception:  # pragma: no cover
    np = None  # type: ignore[assignment]

SAMPLE_RATE = 16000
MIN_SECONDS = 0.6


def _mel_filterbank(n_filters: int, n_fft: int, sr: int) -> Any:
    def hz_to_mel(f: float) -> float:
        return 2595.0 * math.log10(1.0 + f / 700.0)

    def mel_to_hz(m: Any) -> Any:
        return 700.0 * (10 ** (m / 2595.0) - 1.0)

    mels = np.linspace(hz_to_mel(100.0), hz_to_mel(sr / 2 - 300.0), n_filters + 2)
    bins = np.floor((n_fft + 1) * mel_to_hz(mels) / sr).astype(int)
    fb = np.zeros((n_filters, n_fft // 2 + 1))
    for m in range(1, n_filters + 1):
        lo, c, hi = bins[m - 1], bins[m], bins[m + 1]
        for k in range(lo, c):
            fb[m - 1, k] = (k - lo) / max(1, c - lo)
        for k in range(c, hi):
            fb[m - 1, k] = (hi - k) / max(1, hi - c)
    return fb


_FB_CACHE: dict[tuple[int, int, int], Any] = {}


def mfcc(pcm: Any, sr: int = SAMPLE_RATE, n_mfcc: int = 20, n_filters: int = 40) -> Any:
    """MFCC matrix (frames x n_mfcc) for float32 mono audio in [-1, 1]."""
    frame, hop, n_fft = int(0.025 * sr), int(0.010 * sr), 512
    x = np.asarray(pcm, dtype=np.float32)
    x = np.append(x[0], x[1:] - 0.97 * x[:-1])  # pre-emphasis
    if len(x) < frame:
        return np.zeros((0, n_mfcc))
    n_frames = 1 + (len(x) - frame) // hop
    idx = np.arange(frame)[None, :] + hop * np.arange(n_frames)[:, None]
    frames = x[idx] * np.hamming(frame)
    power = (np.abs(np.fft.rfft(frames, n_fft)) ** 2) / n_fft
    key = (n_filters, n_fft, sr)
    fb = _FB_CACHE.get(key)
    if fb is None:
        fb = _FB_CACHE[key] = _mel_filterbank(n_filters, n_fft, sr)
    energies = np.log(np.maximum(power @ fb.T, 1e-10))
    # DCT-II
    n = np.arange(n_filters)
    basis = np.cos(np.pi / n_filters * (n[None, :] + 0.5) * np.arange(n_mfcc)[:, None])
    feats = energies @ basis.T
    # Keep voiced/energetic frames only (radio has squelch noise between words)
    e = energies.mean(axis=1)
    keep = e > (np.percentile(e, 30) if len(e) > 10 else -np.inf)
    return feats[keep]


def embed(pcm: Any, sr: int = SAMPLE_RATE) -> Any | None:
    """80-dim L2-normalised voice embedding, or None when unavailable."""
    if np is None or pcm is None or len(pcm) < MIN_SECONDS * sr:
        return None
    m = mfcc(pcm, sr)
    if len(m) < 20:
        return None
    m = m[:, 1:]  # drop c0 (loudness)
    d = np.diff(m, axis=0)
    v = np.concatenate([m.mean(0), m.std(0), d.mean(0), d.std(0)])
    v = (v - v.mean()) / (v.std() + 1e-9)
    norm = np.linalg.norm(v)
    return v / norm if norm > 0 else None


def cosine(a: Any, b: Any) -> float:
    return float(np.dot(a, b) / ((np.linalg.norm(a) * np.linalg.norm(b)) + 1e-9))


@dataclass
class _Print:
    vec: Any
    n: int
    updated: float


class VoiceCache:
    """Controller voiceprint per (feed, shift), in memory, LRU-bounded, 8 h TTL."""

    def __init__(self, *, shift_s: float = 8 * 3600, min_samples: int = 3, match_cos: float = 0.80,
                 spread: float = 0.15, learn_min_text_score: float = 0.3, max_feeds: int = 2000,
                 clock: Callable[[], float] = time.time):
        self.shift_s = shift_s
        self.min_samples = min_samples
        self.match_cos = match_cos
        self.spread = spread
        self.learn_min = learn_min_text_score
        self.max_feeds = max_feeds
        self._clock = clock
        self._prints: OrderedDict[tuple[str, int], _Print] = OrderedDict()
        self._lock = threading.Lock()

    def _key(self, feed_id: str, at: float | None = None) -> tuple[str, int]:
        t = self._clock() if at is None else at
        return (feed_id, int(t // self.shift_s))

    def feature(self, feed_id: str, emb: Any | None, at: float | None = None) -> float:
        """Voice feature in [-1, 1]: + sounds like this shift's controller, - does not, 0 unknown."""
        if emb is None or np is None:
            return 0.0
        with self._lock:
            p = self._prints.get(self._key(feed_id, at))
            if p is None or p.n < self.min_samples:
                return 0.0
            sim = cosine(emb, p.vec)
        return max(-1.0, min(1.0, (sim - self.match_cos) / self.spread))

    def learn(self, feed_id: str, emb: Any | None, text_score: float, at: float | None = None) -> bool:
        """Fold an embedding into the controller print when the text alone strongly says ATC."""
        if emb is None or np is None or text_score < self.learn_min:
            return False
        key = self._key(feed_id, at)
        now = self._clock()
        with self._lock:
            p = self._prints.get(key)
            if p is None:
                self._prints[key] = _Print(np.array(emb, copy=True), 1, now)
            else:
                p.vec = (p.vec * p.n + emb) / (p.n + 1)
                p.n = min(p.n + 1, 500)
                p.updated = now
                self._prints.move_to_end(key)
            self._evict(now)
        return True

    def _evict(self, now: float) -> None:
        stale = [k for k, p in self._prints.items() if now - p.updated > self.shift_s]
        for k in stale:
            del self._prints[k]
        while len(self._prints) > self.max_feeds:
            self._prints.popitem(last=False)

    def samples(self, feed_id: str, at: float | None = None) -> int:
        with self._lock:
            p = self._prints.get(self._key(feed_id, at))
            return p.n if p else 0

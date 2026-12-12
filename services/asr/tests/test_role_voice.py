from __future__ import annotations

import pytest

from squelch_asr.normalize import normalize_text
from squelch_asr.role import addressed_callsign, classify


def role(extractor, text, voice=0.0):
    toks = normalize_text(text)
    calls, _ = extractor.extract(toks)
    return classify(toks, calls, voice)


@pytest.mark.parametrize("text,expected", [
    ("United 2209, runway 28 left, cleared to land.", "atc"),
    ("Cleared to land 28 left, United 2209.", "pilot"),
    ("San Francisco tower, United five seventy four, ILS two eight left.", "pilot"),
    ("Tower, Alaska three thirty one, holding short one right, ready.", "pilot"),
    ("Over to departure, Alaska three thirty one, good day.", "pilot"),
    ("Mayday, mayday, mayday, Delta eleven twenty three, bird strike.", "pilot"),
    ("Delta eleven twenty three, roger mayday, turn right heading one two zero.", "atc"),
    ("United five seventy four, say again, was that for you?", "atc"),
    ("Aircraft holding the mic on tower, check your push to talk. Alaska three thirty one, runway one right, "
     "line up and wait.", "atc"),
    ("Uh, seventy four, affirmative.", "pilot"),
    ("Cleared to land.", "unknown"),
])
def test_roles(extractor, text, expected) -> None:
    assert role(extractor, text).role == expected


def test_voice_breaks_ties(extractor) -> None:
    assert role(extractor, "Cleared to land.", voice=1.0).role == "atc"
    assert role(extractor, "Cleared to land.", voice=-1.0).role == "pilot"


def test_weights(extractor) -> None:
    r = role(extractor, "United 2209, runway 28 left, cleared to land.", voice=0.5)
    assert r.score == pytest.approx(0.45 * r.position + 0.30 * r.phrase + 0.25 * 0.5, abs=1e-4)


def test_addressed_callsign(extractor) -> None:
    toks = normalize_text("United five seventy four, caution similar callsign United five forty seven")
    calls, _ = extractor.extract(toks)
    assert addressed_callsign("atc", calls).callsign == "UAL574"
    assert addressed_callsign("pilot", calls).callsign == "UAL547"
    assert addressed_callsign("atc", []) is None


def test_voice_cache_degrades_and_learns() -> None:
    np = pytest.importorskip("numpy")
    from squelch_asr.voice import VoiceCache, embed

    now = {"t": 1_000_000.0}
    cache = VoiceCache(min_samples=2, clock=lambda: now["t"])
    assert cache.feature("f", None) == 0.0
    sr = 16000
    t = np.arange(int(1.5 * sr)) / sr
    rng = np.random.default_rng(1)

    def voice(f0):
        sig = sum(np.sin(2 * np.pi * f0 * k * t) / k for k in range(1, 12))
        env = (np.sin(2 * np.pi * 3 * t) > 0).astype(float)
        return (0.3 * sig * env + 0.01 * rng.standard_normal(len(t))).astype(np.float32)

    ctrl = embed(voice(200))
    assert ctrl is not None and embed(np.zeros(100, dtype=np.float32)) is None
    assert cache.feature("f", ctrl) == 0.0  # no voiceprint yet
    assert not cache.learn("f", ctrl, text_score=0.1)  # text not confident enough
    assert cache.learn("f", ctrl, text_score=0.6)
    assert cache.learn("f", embed(voice(201)), text_score=0.6)
    assert cache.samples("f") == 2
    assert cache.feature("f", embed(voice(200))) > 0.5
    # next shift: fresh voiceprint, feature back to 0
    now["t"] += 8 * 3600
    assert cache.feature("f", ctrl) == 0.0

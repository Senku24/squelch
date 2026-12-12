from __future__ import annotations

import re

import pytest

from squelch_asr.eval import callsign_recall, wer
from squelch_asr.normalize import normalize_text
from squelch_asr.normalize.callsigns import distinct


def calls(extractor, text: str) -> list[str]:
    c, _ = extractor.extract(normalize_text(text))
    return distinct(c)


@pytest.mark.parametrize("text,expected", [
    ("United twenty-two zero nine, runway two eight left, cleared to land", ["UAL2209"]),
    ("Speedbird one seven heavy, contact approach", ["BAW17"]),
    ("Air Canada eight five nine, taxi via Alpha", ["ACA859"]),
    ("Jazz seven one two four, hold short", ["JZA7124"]),
    ("Sky West fifty four zero two", ["SKW5402"]),
    ("SkyWest fifty four zero two", ["SKW5402"]),
    ("Air India one zero one, pushback approved", ["AIC101"]),
    ("Brickyard thirty four sixty", ["RPA3460"]),
    ("November one two three alpha bravo, report midfield", ["N123AB"]),
    ("Charlie Golf Kilo Lima Mike, cleared to land", ["CGKLM"]),
    ("United five seventy four, caution similar callsign United five forty seven", ["UAL574", "UAL547"]),
    ("maintain three thousand, squawk four five two one", []),
])
def test_extract(extractor, text, expected) -> None:
    assert calls(extractor, text) == expected


def test_heavy_flag(extractor) -> None:
    c, _ = extractor.extract(normalize_text("American fourteen fifty two heavy, reduce speed"))
    assert c[0].callsign == "AAL1452" and c[0].suffix == "heavy" and c[0].heavy


def test_fragments(extractor) -> None:
    _, f = extractor.extract(normalize_text("Roger, cleared to land, United."))
    assert [(x.kind, x.value) for x in f] == [("telephony", "UAL")]
    _, f = extractor.extract(normalize_text("Uh, seventy four, affirmative."))
    assert [(x.kind, x.value) for x in f] == [("digits", "74")]
    _, f = extractor.extract(normalize_text("Squawk four five two one"))
    assert f == []


def test_scenario_callsign_recall(extractor, scenarios) -> None:
    """WP8 gate on the simulator scenario texts: callsign recall > 95% wherever the callsign is spoken."""
    number_word = r"(zero|one|two|three|four|five|six|seven|eight|nine|niner|ten|eleven|twelve|thirteen|" \
        r"fourteen|fifteen|sixteen|seventeen|eighteen|nineteen|twenty|thirty|forty|fifty|sixty|seventy|eighty|ninety)"
    pairs = []
    for sc in scenarios:
        for tx in sc.get("transmissions", []):
            text, cs = tx.get("text"), tx.get("callsign")
            if not text or not cs:
                continue
            spoken = extractor.table.spoken(cs[:3])
            # only lines that speak telephony + number (not "Cleared to land." or "Roger, United.")
            if spoken and re.search(re.escape(spoken.lower()) + r"\s+" + number_word, text.lower()):
                pairs.append((text, cs))
    assert len(pairs) > 80
    rep = callsign_recall(pairs, extractor)
    misses = [p for p in pairs if p[1] not in calls(extractor, p[0])]
    assert rep.recall > 0.95, misses


def test_wer_identity_and_formatting() -> None:
    ref = ["United five seventy four, runway two eight left, cleared to land."]
    assert wer(ref, ["United 574 runway 28L cleared to land"]) == 0.0
    assert wer(ref, ["United 574 runway 28R cleared to land"]) == pytest.approx(1 / 7)

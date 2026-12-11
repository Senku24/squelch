from __future__ import annotations

import pytest

from squelch_asr.normalize import RawWord, normalize_text, normalize_words, tokens_text


def norm(s: str) -> str:
    return tokens_text(normalize_text(s))


@pytest.mark.parametrize("spoken,expected", [
    ("United twenty-two zero nine", "United 2209"),
    ("United two two zero nine", "United 2209"),
    ("United five seventy four", "United 574"),
    ("Skywest fifty four zero two", "Skywest 5402"),
    ("Alaska three thirty one", "Alaska 331"),
    ("Delta eleven twenty three", "Delta 1123"),
    ("American fourteen fifty two", "American 1452"),
    ("Southwest nineteen nineteen", "Southwest 1919"),
    ("one hundred sixty two souls", "162 souls"),
    ("one hundred and sixty two souls", "162 souls"),
    ("maintain three thousand", "maintain 3000"),
    ("descend and maintain one one thousand", "descend and maintain 11000"),
    ("climb and maintain eleven thousand", "climb and maintain 11000"),
    ("three thousand five hundred", "3500"),
    ("flight level three five zero", "FL350"),
    ("runway two eight left", "runway 28L"),
    ("cleared to land two eight right", "cleared to land 28R"),
    ("runway one right, line up and wait", "runway 1R, line up and wait"),
    ("runway three six center", "runway 36C"),
    ("heading three three zero", "heading 330"),
    ("wind two niner zero at one four", "wind 290 at 14"),
    ("contact tower one two zero point five", "contact tower 120.500"),
    ("approach one three five point six five", "approach 135.650"),
    ("one two one decimal niner", "121.900"),
    ("squawk four five two one", "squawk 4521"),
    ("altimeter three zero zero one", "altimeter 3001"),
    ("November one two three alpha bravo", "N123AB"),
    ("November four six seven Mike Whiskey", "N467MW"),
    ("Cessna six one seven x-ray yankee", "Cessna N617XY"),
    ("Charlie Foxtrot Alpha Bravo Charlie", "C-FABC"),
    ("one oh one", "101"),
    ("tree fife niner", "359"),
    ("reduce speed to one eight zero", "reduce speed to 180"),
    ("number two, runway two eight right", "number 2, runway 28R"),
    ("re-sequencing", "re-sequencing"),
    ("United 2209 runway 28 left 120.5", "United 2209 runway 28L 120.500"),
    ("descend to 3,000", "descend to 3000"),
])
def test_normalise(spoken: str, expected: str) -> None:
    assert norm(spoken) == expected


def test_punctuation_separates_groups() -> None:
    assert norm("Delta eleven twenty three, two hours of fuel") == "Delta 1123, 2 hours of fuel"


def test_timings_are_merged() -> None:
    words = [RawWord("United", 0, 300, 0.98), RawWord("twenty-two", 300, 700, 0.9),
             RawWord("zero", 700, 850, 0.95), RawWord("nine,", 850, 980, 0.97), RawWord("cleared", 1950, 2300)]
    toks = normalize_words(words)
    assert [t.text for t in toks] == ["United", "2209", "cleared"]
    assert (toks[1].t0_ms, toks[1].t1_ms) == (300, 980)
    assert toks[1].conf == 0.9
    assert toks[1].brk == ","
    assert toks[1].as_word() == {"w": "2209", "t0_ms": 300, "t1_ms": 980, "conf": 0.9}


def test_empty() -> None:
    assert normalize_text("") == []
    assert tokens_text(normalize_text("   ")) == ""

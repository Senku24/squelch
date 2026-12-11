"""Spoken-number and phonetic-alphabet vocabulary (ICAO Annex 10 / FAA AIM pronunciations)."""

from __future__ import annotations

DIGITS: dict[str, int] = {
    "zero": 0, "one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7, "eight": 8,
    "nine": 9,
    # ICAO radiotelephony pronunciations
    "niner": 9, "tree": 3, "fife": 5, "fower": 4,
}
# "oh" counts as zero only right after another number word ("one oh one").
OH_WORDS = {"oh", "o"}

TEENS: dict[str, int] = {
    "ten": 10, "eleven": 11, "twelve": 12, "thirteen": 13, "fourteen": 14, "fifteen": 15, "sixteen": 16,
    "seventeen": 17, "eighteen": 18, "nineteen": 19,
}
TENS: dict[str, int] = {
    "twenty": 20, "thirty": 30, "forty": 40, "fourty": 40, "fifty": 50, "sixty": 60, "seventy": 70,
    "eighty": 80, "ninety": 90,
}
HUNDRED = {"hundred"}
THOUSAND = {"thousand", "tousand"}
POINT = {"point", "decimal", "dayseemal"}

PHONETIC: dict[str, str] = {
    "alpha": "A", "alfa": "A", "bravo": "B", "charlie": "C", "delta": "D", "echo": "E", "foxtrot": "F",
    "golf": "G", "hotel": "H", "india": "I", "juliet": "J", "juliett": "J", "kilo": "K", "lima": "L",
    "mike": "M", "november": "N", "oscar": "O", "papa": "P", "quebec": "Q", "romeo": "R", "sierra": "S",
    "tango": "T", "uniform": "U", "victor": "V", "whiskey": "W", "whisky": "W", "xray": "X", "x-ray": "X",
    "yankee": "Y", "zulu": "Z",
}

RUNWAY_SIDES = {"left": "L", "right": "R", "center": "C", "centre": "C"}

# General-aviation type names that, followed by a tail, mean a US N-number ("Cessna one two three alpha bravo").
GA_TYPES = {
    "cessna", "skyhawk", "skylane", "piper", "cherokee", "archer", "warrior", "cirrus", "bonanza", "baron",
    "mooney", "diamond", "citation", "beech", "beechcraft", "comanche", "seneca", "saratoga", "husky",
    "experimental", "helicopter", "robinson",
}

# Pleasantries that may follow a pilot's callsign at the end of a readback.
TRAILING_PLEASANTRIES = {"good", "day", "g'day", "gday", "thanks", "thank", "you", "so", "long", "cheers",
                         "bye", "goodbye", "sir", "ma'am"}

FILLERS = {"uh", "um", "er", "ah", "erm", "hmm"}

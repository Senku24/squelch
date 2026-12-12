"""Airline telephony table (data/telephony.csv: telephony, icao, iata, country)."""

from __future__ import annotations

import csv
import re
from dataclasses import dataclass
from pathlib import Path

from ..common.config import default_data_path


@dataclass(frozen=True)
class Airline:
    telephony: str
    icao: str
    iata: str
    country: str


def _compact(s: str) -> str:
    return re.sub(r"[^A-Z0-9]", "", s.upper())


class TelephonyTable:
    """Looks up airline telephony phrases. Matching ignores spaces, so "SkyWest", "Sky West" and
    "SKYWEST" are the same, and multi-word designators ("Air Canada") match token sequences."""

    MAX_WORDS = 3

    def __init__(self, airlines: list[Airline]):
        self.airlines = airlines
        self._by_compact: dict[str, Airline] = {}
        self._by_icao: dict[str, Airline] = {}
        for a in airlines:
            self._by_compact.setdefault(_compact(a.telephony), a)
            self._by_icao.setdefault(a.icao, a)

    def match(self, words: list[str]) -> tuple[Airline, int] | None:
        """Longest telephony match at the start of `words`; returns (airline, words consumed)."""
        for n in range(min(self.MAX_WORDS, len(words)), 0, -1):
            a = self._by_compact.get(_compact("".join(words[:n])))
            if a is not None:
                return a, n
        return None

    def by_icao(self, icao: str) -> Airline | None:
        return self._by_icao.get(icao.upper())

    def spoken(self, icao: str) -> str | None:
        a = self.by_icao(icao)
        return a.telephony.title() if a else None

    def __len__(self) -> int:
        return len(self.airlines)


def load_telephony(path: str | None = None) -> TelephonyTable:
    p = Path(path or default_data_path("telephony.csv"))
    airlines: list[Airline] = []
    with p.open(newline="", encoding="utf-8") as f:
        for row in csv.DictReader(f):
            tel = (row.get("telephony") or "").strip().upper()
            icao = (row.get("icao") or "").strip().upper()
            if not tel or not re.fullmatch(r"[A-Z]{3}", icao):
                continue
            airlines.append(Airline(tel, icao, (row.get("iata") or "").strip().upper(),
                                    (row.get("country") or "").strip().upper()))
    return TelephonyTable(airlines)

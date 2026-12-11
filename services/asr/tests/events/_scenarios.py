"""Minimal reader for tools/simulator/scenarios/*.yaml (flow-style lines only), so rule tests run
on the real scenario texts without a YAML dependency."""

from __future__ import annotations

import hashlib
import itertools
import re
from dataclasses import dataclass
from datetime import UTC, datetime, timedelta
from pathlib import Path

from squelch_asr.events.models import PositionMsg

SCENARIOS = Path(__file__).resolve().parents[4] / "tools" / "simulator" / "scenarios"
T0 = datetime(2026, 12, 9, 16, 30, tzinfo=UTC)

_PAIR = re.compile(r'(\w+):\s*("(?:[^"\\]|\\.)*"|[^,}]+)')


def _flow(line: str) -> dict[str, str]:
    body = line[line.index("{") + 1 : line.rindex("}")]
    out = {}
    for k, v in _PAIR.findall(body):
        v = v.strip()
        out[k] = v[1:-1] if v.startswith('"') else v
    return out


@dataclass
class Tx:
    at: float
    feed: str
    speaker: str
    callsign: str
    text: str


@dataclass
class Aircraft:
    icao24: str
    callsign: str
    points: list[dict[str, str]]


@dataclass
class Scenario:
    feeds: dict[str, str]  # label -> id
    transmissions: list[Tx]
    aircraft: list[Aircraft]


def load(name: str) -> Scenario:
    lines = (SCENARIOS / f"{name}.yaml").read_text().splitlines()
    feeds: dict[str, str] = {}
    txs: list[Tx] = []
    aircraft: list[Aircraft] = []
    section = ""
    for ln in lines:
        s = ln.strip()
        if not ln.startswith(" ") and s.endswith(":"):
            section = s[:-1]
            continue
        if section == "feeds" and s.startswith("- {"):
            d = _flow(s)
            feeds[d["label"]] = d["id"]
        elif section == "transmissions" and s.startswith("- {"):
            d = _flow(s)
            txs.append(Tx(float(d["at"]), d["feed"], d["speaker"], d.get("callsign", ""), d["text"]))
        elif section == "aircraft":
            if s.startswith("- icao24:"):
                aircraft.append(Aircraft(s.split(":", 1)[1].strip(), "", []))
            elif s.startswith("callsign:") and aircraft:
                aircraft[-1].callsign = s.split(":", 1)[1].strip()
            elif s.startswith("- {") and aircraft:
                aircraft[-1].points.append(_flow(s))
    return Scenario(feeds, txs, aircraft)


def tx_id(feed_id: str, at: datetime) -> str:
    """Same shape as ingest: hex(sha256(feed_id || start_ts_ms))[0:32]."""
    return hashlib.sha256(f"{feed_id}{int(at.timestamp() * 1000)}".encode()).hexdigest()[:32]


def positions(ac: Aircraft, t0: datetime = T0, step: float = 1.0) -> list[PositionMsg]:
    """1 Hz linear interpolation of a scenario track, like the fused stream."""
    pts = ac.points
    out: list[PositionMsg] = []
    squawk = None
    for a, b in itertools.pairwise(pts):
        ta, tb = float(a["t"]), float(b["t"])
        squawk = a.get("squawk", squawk)
        t = ta
        while t < tb:
            f = (t - ta) / (tb - ta)

            def lerp(k: str, a: dict[str, str] = a, b: dict[str, str] = b, f: float = f) -> float:
                return float(a[k]) + (float(b[k]) - float(a[k])) * f

            out.append(
                PositionMsg(
                    icao24=ac.icao24,
                    ts=t0 + timedelta(seconds=t),
                    lat=lerp("lat"),
                    lon=lerp("lon"),
                    alt_ft=round(lerp("alt_ft")),
                    gs_kt=lerp("gs_kt"),
                    squawk=squawk,
                    callsign=ac.callsign,
                    on_ground=a.get("on_ground") == "true",
                    phase="unknown",
                )
            )
            t += step
    last = pts[-1]
    out.append(
        PositionMsg(
            icao24=ac.icao24,
            ts=t0 + timedelta(seconds=float(last["t"])),
            lat=float(last["lat"]),
            lon=float(last["lon"]),
            alt_ft=int(last["alt_ft"]),
            gs_kt=float(last["gs_kt"]),
            squawk=last.get("squawk", squawk),
            callsign=ac.callsign,
            on_ground=last.get("on_ground") == "true",
        )
    )
    return out

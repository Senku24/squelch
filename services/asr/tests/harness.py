"""Scenario harness: replays a simulator scenario through the Processor with fakes.

Positions come from the scenario's aircraft tracks (linear interpolation, phase from altitude
trend); audio is a placeholder; the fake engine returns each transmission's scenario text.
"""

from __future__ import annotations

import math
from dataclasses import dataclass
from datetime import UTC, datetime, timedelta

from squelch_asr.attribution import Candidate, PreviousTx
from squelch_asr.attribution.geo import facility_area
from squelch_asr.attribution.repo import FeedContext
from squelch_asr.common.fakes import FakePublisher
from squelch_asr.common.flags import Flags
from squelch_asr.common.s3 import MemoryStore as Objects
from squelch_asr.engines.fake import FakeEngine
from squelch_asr.pipeline import Deps, Job, PipelineConfig, Processor
from squelch_asr.store import MemoryStore

BASE = datetime(2026, 12, 9, 16, 0, 0, tzinfo=UTC)
KSFO = (37.6213, -122.3790)
WORD_S = 0.33


def bearing(lat1: float, lon1: float, lat2: float, lon2: float) -> float:
    dy = lat2 - lat1
    dx = (lon2 - lon1) * math.cos(math.radians((lat1 + lat2) / 2))
    return (math.degrees(math.atan2(dx, dy)) + 360) % 360


def interp(track: list[dict], t: float) -> dict:
    pts = sorted(track, key=lambda p: p["t"])
    on_ground = False
    squawk = None
    for p in pts:
        if p["t"] <= t:
            on_ground = p.get("on_ground", False)
            squawk = p.get("squawk", squawk)
    if t <= pts[0]["t"]:
        a, b = pts[0], pts[1]
        f = 0.0
    elif t >= pts[-1]["t"]:
        a, b = pts[-2], pts[-1]
        f = 1.0
    else:
        a = max((p for p in pts if p["t"] <= t), key=lambda p: p["t"])
        b = min((p for p in pts if p["t"] > t), key=lambda p: p["t"])
        f = (t - a["t"]) / (b["t"] - a["t"])
    lat = a["lat"] + (b["lat"] - a["lat"]) * f
    lon = a["lon"] + (b["lon"] - a["lon"]) * f
    alt = a["alt_ft"] + (b["alt_ft"] - a["alt_ft"]) * f
    gs = a.get("gs_kt", 0) + (b.get("gs_kt", 0) - a.get("gs_kt", 0)) * f
    moving = abs(b["lat"] - a["lat"]) + abs(b["lon"] - a["lon"]) > 1e-6
    track_deg = bearing(a["lat"], a["lon"], b["lat"], b["lon"]) if moving else None
    climb = b["alt_ft"] - a["alt_ft"]
    if on_ground:
        phase = "takeoff" if gs >= 60 and climb >= 0 and b["alt_ft"] > 100 else "ground"
    elif climb < -50:
        phase = "approach" if alt < 5000 else "descent"
    elif climb > 50:
        phase = "takeoff" if alt < 1500 else "climb"
    else:
        phase = "approach" if alt < 3000 else "cruise"
    return {"lat": lat, "lon": lon, "alt": alt, "track": track_deg, "phase": phase, "on_ground": on_ground,
            "squawk": squawk}


@dataclass
class TxRecord:
    job: Job
    truth_callsign: str | None
    truth_speaker: str


class ScenarioRepo:
    def __init__(self, scenario: dict, blocked: frozenset[str] = frozenset(), feed_kind: str = "tower"):
        self.sc = scenario
        self._blocked = blocked
        self.feed_kind = feed_kind
        self.records: list[TxRecord] = []
        self.store: MemoryStore | None = None

    def feed_context(self, feed_id: str) -> FeedContext:
        geom = {"type": "Point", "coordinates": [KSFO[1], KSFO[0]], "radius_nm": 5}
        return FeedContext(feed_id, self.feed_kind, "SFO Tower", "airport",
                           facility_area(self.feed_kind, geom, KSFO[0], KSFO[1]), 0.0)

    def blocked(self) -> frozenset[str]:
        return self._blocked

    def candidates(self, ctx: FeedContext, start: datetime, end: datetime) -> list[Candidate]:
        t = ((start - BASE).total_seconds() + (end - BASE).total_seconds()) / 2
        out = []
        for ac in self.sc.get("aircraft", []):
            if ac["icao24"] in self._blocked:
                continue
            p = interp(ac["track"], t)
            if ctx.area is None or not ctx.area.contains(p["lat"], p["lon"]):
                continue
            out.append(Candidate(ac["icao24"], ac.get("callsign"), p["phase"], p["track"], p["on_ground"],
                                 False, p["lat"], p["lon"]))
        return out

    def previous(self, feed_id: str, transmission_id: str, start: datetime) -> PreviousTx | None:
        assert self.store is not None
        prev = [r for r in self.records if r.job.start < start and r.job.transmission_id != transmission_id]
        if not prev:
            return None
        job = max(prev, key=lambda r: r.job.start).job
        tr = self.store.transcripts.get((job.transmission_id, "asr-final-2026.12"))
        at = self.store.attributions.get((job.transmission_id, "attr-2026.12/final"))
        return PreviousTx(job.transmission_id, job.end, tr.speaker_role if tr else None,
                          tuple(tr.callsigns) if tr else (), at.icao24 if at else None, at.score if at else None)


def build(scenario: dict, *, stream: bool = True, blocked: frozenset[str] = frozenset(),
          flags: dict | None = None, feed_kind: str = "tower"):
    texts: dict[str, str] = {}
    jobs: list[TxRecord] = []
    objects = Objects()
    feed_id = scenario["feeds"][0]["id"]
    for i, tx in enumerate(scenario.get("transmissions", [])):
        if "text" not in tx:
            continue
        start = BASE + timedelta(seconds=float(tx["at"]))
        dur = max(0.8, len(tx["text"].split()) * WORD_S)
        end = start + timedelta(seconds=dur)
        tid = f"{scenario['_name'][:8]}{i:024d}"[:32]
        uri = f"s3://mem/audio/{tid}.ogg"
        objects.objects[uri] = b"OggS-placeholder"
        texts[tid] = tx["text"]
        jobs.append(TxRecord(Job(tid, feed_id, start, end, uri, "live", f"trace-{i}"), tx.get("callsign"),
                             tx["speaker"]))
    repo = ScenarioRepo(scenario, blocked, feed_kind)
    store = MemoryStore()
    repo.store = store
    pub = FakePublisher()
    clock_now = {"t": BASE.timestamp()}
    deps = Deps(
        store=store, repo=repo, publisher=pub, objects=objects,
        stream_engine=FakeEngine(texts) if stream else None, final_engine=FakeEngine(texts),
        extractor=None,  # set by caller
        flags=Flags(lambda: dict(flags or {})), voice=None, decoder=None,
        clock=lambda: clock_now["t"],
    )
    return deps, repo, store, pub, jobs, clock_now


def run(deps, repo, jobs, clock_now, cfg: PipelineConfig | None = None):
    proc = Processor(deps, cfg or PipelineConfig())
    for rec in jobs:
        clock_now["t"] = rec.job.end_epoch + 0.2
        repo.records.append(rec)
        if deps.stream_engine is not None:
            proc.run_stream(rec.job)
        proc.run_final(rec.job)
    return proc

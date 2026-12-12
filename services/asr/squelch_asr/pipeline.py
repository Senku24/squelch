"""Per-transmission processing: streaming captions, final transcript, speaker role, attribution.

    transmissions.closed
      -> fetch Ogg Opus from S3 -> decode 16 kHz
      -> STREAM pass (small model, beam 1): publish transcripts.partial after every decoded segment
         (API pushes `caption` final=false), write transcript rank 0, attribute, publish attributions
      -> FINAL pass (large model): write transcript rank 1, publish transcripts, attribute, publish
         attributions (the API serves the latest attribution, so the final one wins)

Audio never waits on this: the relay reads ingest directly. Backlog: jobs whose transmission ended
more than ASR_STREAM_SKIP_AFTER ago (and backfill) skip the streaming pass; anything published more
than ASR_DELAYED_AFTER after the transmission ended carries `delayed: true`.
"""

from __future__ import annotations

import logging
import time
from collections.abc import Callable
from dataclasses import dataclass, field
from datetime import datetime
from typing import Any

from .attribution import AttrContext, AttrParams, AttrResult, attribute, inherit
from .attribution.repo import AttributionRepo, FeedContext
from .common import metrics, topics
from .common.flags import Flags
from .common.kafka import Message, Publisher
from .common.logging import log_context
from .common.s3 import ObjectStore
from .common.timeutil import parse_ts
from .engines import AsrSegment, Engine, Request
from .normalize import CallsignExtractor, RawWord, Token, normalize_words, tokens_text
from .normalize.callsigns import Callsign, Fragment, distinct
from .role import RoleResult, addressed_callsign, classify
from .store import AttributionRow, Store, TranscriptRow
from .voice import VoiceCache, embed

log = logging.getLogger("squelch.asr.pipeline")

M_LATENCY = metrics.histogram("transcript_latency_seconds", "Transmission end to caption/transcript publish",
                              ("stage",), buckets=metrics.LATENCY_BUCKETS)
M_ATTR_SCORE = metrics.histogram("attribution_score", "Best attribution score per transmission",
                                 buckets=(0.1, 0.2, 0.3, 0.4, 0.5, 0.6, 0.7, 0.75, 0.8, 0.85, 0.9, 0.95, 1.0))
M_ATTR_NULL = metrics.counter("attribution_null_total", "Attributions written with icao24 = null", ("reason",))
M_ENGINE = metrics.histogram("asr_engine_seconds", "ASR decode time per transmission", ("model",),
                             buckets=metrics.LATENCY_BUCKETS)
M_ROLE = metrics.counter("asr_speaker_role_total", "Final transcripts by speaker role", ("role",))
M_DELAYED = metrics.counter("asr_delayed_total", "Captions/transcripts published late (backlog)", ("stage",))
M_SKIPPED = metrics.counter("asr_stream_skipped_total", "Jobs that skipped the streaming pass", ("reason",))
M_CALLSIGNS = metrics.counter("asr_callsigns_total", "Callsigns extracted from final transcripts")


class PermanentError(Exception):
    """Retrying will not help (bad payload, missing audio object): dead-letter the message."""


@dataclass(frozen=True)
class PipelineConfig:
    stream_version: str = "asr-stream-2026.12"
    final_version: str = "asr-final-2026.12"
    stream_rank: int = 0
    final_rank: int = 1
    attr_version: str = "attr-2026.12"
    delayed_after_s: float = 10.0
    stream_skip_after_s: float = 30.0
    attr_min_default: float = 0.75
    attr_margin_default: float = 0.20
    attr_similar_jw: float = 0.90
    runway_tolerance_deg: float = 20.0
    inherit_window_s: float = 6.0
    voice_enabled: bool = True


@dataclass
class Deps:
    store: Store
    repo: AttributionRepo
    publisher: Publisher
    objects: ObjectStore
    stream_engine: Engine | None
    final_engine: Engine
    extractor: CallsignExtractor
    flags: Flags
    voice: VoiceCache | None = None
    decoder: Callable[[bytes], Any] | None = None
    clock: Callable[[], float] = time.time


@dataclass
class Job:
    transmission_id: str
    feed_id: str
    start: datetime
    end: datetime
    audio_uri: str
    source: str
    trace_id: str | None
    msg: Message | None = None
    attempts: int = 0
    pcm: Any = None
    embedding: Any = None
    audio_loaded: bool = False
    stream_done: bool = False
    feed_ctx: FeedContext | None = None
    extra: dict[str, Any] = field(default_factory=dict)

    @property
    def end_epoch(self) -> float:
        return self.end.timestamp()

    @property
    def duration_s(self) -> float:
        return max(0.0, (self.end - self.start).total_seconds())


@dataclass
class Analysis:
    tokens: list[Token]
    calls: list[Callsign]
    fragments: list[Fragment]
    role: RoleResult
    confidence: float


def job_from_message(msg: Message) -> Job:
    try:
        p = topics.validate(topics.TRANSMISSIONS_CLOSED, msg.value)
        return Job(
            transmission_id=str(p["transmission_id"]),
            feed_id=str(p["feed_id"]),
            start=parse_ts(p["start_ts"]),
            end=parse_ts(p["end_ts"]),
            audio_uri=str(p["audio_uri"]),
            source=str(p["source"]),
            trace_id=msg.trace_id,
            msg=msg,
        )
    except (topics.PayloadError, ValueError, KeyError, TypeError) as e:
        raise PermanentError(f"bad transmissions.closed payload: {e}") from e


def raw_words(segments: list[AsrSegment]) -> list[RawWord]:
    out: list[RawWord] = []
    for s in segments:
        for w in s.words:
            out.append(RawWord(w.w, int(round(w.start_s * 1000)), int(round(w.end_s * 1000)), w.prob))
    return out


def _confidence(tokens: list[Token], segments: list[AsrSegment]) -> float:
    confs = [t.conf for t in tokens if t.conf is not None]
    if confs:
        return round(sum(confs) / len(confs), 3)
    lps = [s.avg_logprob for s in segments if s.avg_logprob is not None]
    if lps:
        import math

        return round(max(0.0, min(1.0, math.exp(sum(lps) / len(lps)))), 3)
    return 0.0


class Processor:
    def __init__(self, deps: Deps, cfg: PipelineConfig = PipelineConfig()):
        self.d = deps
        self.cfg = cfg

    # ------------------------------------------------------------ helpers
    def lag_s(self, job: Job) -> float:
        return max(0.0, self.d.clock() - job.end_epoch)

    def wants_stream(self, job: Job) -> tuple[bool, str]:
        if self.d.stream_engine is None:
            return False, "no_stream_engine"
        if job.source != "live":
            return False, "backfill"
        if self.lag_s(job) > self.cfg.stream_skip_after_s:
            return False, "stale"
        return True, ""

    def _load_audio(self, job: Job) -> None:
        if job.audio_loaded:
            return
        try:
            data = self.d.objects.get(job.audio_uri)
        except FileNotFoundError as e:
            raise PermanentError(f"audio object missing: {job.audio_uri}") from e
        except Exception as e:
            if type(e).__name__ in ("NoSuchKey",) or "NoSuchKey" in str(e) or "404" in str(e):
                raise PermanentError(f"audio object missing: {job.audio_uri}") from e
            raise
        if self.d.decoder is not None:
            job.pcm = self.d.decoder(data)
            if self.cfg.voice_enabled and self.d.voice is not None:
                try:
                    job.embedding = embed(job.pcm)
                except Exception:  # voice is optional: degrade to 0
                    job.embedding = None
        job.audio_loaded = True

    def _analyse(self, job: Job, segments: list[AsrSegment]) -> Analysis:
        tokens = normalize_words(raw_words(segments))
        calls, frags = self.d.extractor.extract(tokens)
        voice = 0.0
        if self.d.voice is not None and job.embedding is not None:
            voice = self.d.voice.feature(job.feed_id, job.embedding, at=job.end_epoch)
        role = classify(tokens, calls, voice)
        return Analysis(tokens, calls, frags, role, _confidence(tokens, segments))

    def _delayed(self, job: Job, stage: str) -> bool:
        late = self.lag_s(job) > self.cfg.delayed_after_s
        if late:
            M_DELAYED.labels(stage).inc()
        return late

    def _params(self) -> AttrParams:
        return AttrParams(
            min_score=self.d.flags.number("attr_min", self.cfg.attr_min_default),
            min_margin=self.d.flags.number("attr_margin", self.cfg.attr_margin_default),
            similar_jw=self.d.flags.number("attr_similar_jw", self.cfg.attr_similar_jw),
            runway_tolerance_deg=self.cfg.runway_tolerance_deg,
            inherit_window_s=self.cfg.inherit_window_s,
        )

    # ------------------------------------------------------------ stream pass
    def run_stream(self, job: Job) -> Analysis | None:
        with log_context(trace_id=job.trace_id, feed_id=job.feed_id, transmission_id=job.transmission_id):
            self._load_audio(job)
            assert self.d.stream_engine is not None
            t0 = time.monotonic()
            segments: list[AsrSegment] = []
            first = True
            delayed = self._delayed(job, "caption")
            req = Request(job.transmission_id, job.audio_uri, job.pcm, job.duration_s)
            for seg in self.d.stream_engine.transcribe(req):
                segments.append(seg)
                tokens = normalize_words(raw_words(segments))
                if not tokens:
                    continue
                payload: dict[str, Any] = {
                    "schema_version": 1,
                    "transmission_id": job.transmission_id,
                    "feed_id": job.feed_id,
                    "words": [t.as_word() for t in tokens],
                    "model_version": self.cfg.stream_version,
                }
                if delayed:
                    payload["delayed"] = True
                self.d.publisher.publish(topics.TRANSCRIPTS_PARTIAL, job.feed_id, payload, job.trace_id)
                if first:
                    first = False
                    lat = self.lag_s(job)
                    M_LATENCY.labels("caption").observe(lat)
                    log.info("first caption published", extra={"latency_ms": int(lat * 1000),
                                                               "model_version": self.cfg.stream_version})
            M_ENGINE.labels(self.cfg.stream_version).observe(time.monotonic() - t0)
            a = self._analyse(job, segments)
            self.d.store.upsert_transcript(TranscriptRow(
                job.transmission_id, self.cfg.stream_version, self.cfg.stream_rank, tokens_text(a.tokens),
                [t.as_word() for t in a.tokens], a.role.role, distinct(a.calls), a.confidence))
            self._attribute(job, a, f"{self.cfg.attr_version}/stream")
            job.stream_done = True
            return a

    # ------------------------------------------------------------ final pass
    def run_final(self, job: Job) -> Analysis:
        with log_context(trace_id=job.trace_id, feed_id=job.feed_id, transmission_id=job.transmission_id):
            self._load_audio(job)
            t0 = time.monotonic()
            req = Request(job.transmission_id, job.audio_uri, job.pcm, job.duration_s)
            segments = list(self.d.final_engine.transcribe(req))
            M_ENGINE.labels(self.cfg.final_version).observe(time.monotonic() - t0)
            a = self._analyse(job, segments)
            text = tokens_text(a.tokens)
            words = [t.as_word() for t in a.tokens]
            callsigns = distinct(a.calls)
            self.d.store.upsert_transcript(TranscriptRow(
                job.transmission_id, self.cfg.final_version, self.cfg.final_rank, text, words, a.role.role,
                callsigns, a.confidence))
            payload: dict[str, Any] = {
                "schema_version": 1,
                "transmission_id": job.transmission_id,
                "feed_id": job.feed_id,
                "text": text,
                "words": words,
                "speaker_role": a.role.role,
                "callsigns": callsigns,
                "confidence": a.confidence,
                "model_version": self.cfg.final_version,
                "rank": self.cfg.final_rank,
            }
            label = self._speaker_label(job, a)
            if label:
                payload["speaker_label"] = label
            if self._delayed(job, "final"):
                payload["delayed"] = True
            self.d.publisher.publish(topics.TRANSCRIPTS, job.feed_id, payload, job.trace_id)
            lat = self.lag_s(job)
            M_LATENCY.labels("final").observe(lat)
            M_ROLE.labels(a.role.role).inc()
            M_CALLSIGNS.inc(len(callsigns))
            log.info("final transcript published", extra={
                "latency_ms": int(lat * 1000), "speaker_role": a.role.role, "callsigns": callsigns,
                "role_score": a.role.score, "model_version": self.cfg.final_version})
            # Teach the shift's controller voiceprint only from transmissions the text alone calls ATC.
            if self.d.voice is not None and job.embedding is not None:
                self.d.voice.learn(job.feed_id, job.embedding, a.role.text_score, at=job.end_epoch)
            self._attribute(job, a, f"{self.cfg.attr_version}/final")
            return a

    def _speaker_label(self, job: Job, a: Analysis) -> str | None:
        if a.role.role == "atc":
            ctx = job.feed_ctx or self.d.repo.feed_context(job.feed_id)
            return ctx.label if ctx else None
        if a.role.role == "pilot" and a.calls:
            return addressed_callsign("pilot", a.calls).display or None  # type: ignore[union-attr]
        return None

    # ------------------------------------------------------------ attribution
    def _attribute(self, job: Job, a: Analysis, model_version: str) -> AttrResult:
        params = self._params()
        ctx = job.feed_ctx or self.d.repo.feed_context(job.feed_id)
        job.feed_ctx = ctx
        if ctx is None or ctx.area is None:
            result = AttrResult(None, 0.0, None, "none", None, "feed_not_attributable")
        else:
            blocked = self.d.repo.blocked()
            cands = self.d.repo.candidates(ctx, job.start, job.end)
            target = addressed_callsign(a.role.role, a.calls)
            if target is not None:
                actx = AttrContext(
                    feed_kind=ctx.kind,
                    mentions_squawk=any(t.low == "squawk" for t in a.tokens),
                    runways=tuple(t.text for t in a.tokens if t.kind == "runway"),
                    magvar_deg=ctx.magvar_deg,
                )
                result = attribute(cands, target.callsign, actx, params, blocked)
            elif a.role.role != "atc":
                prev = self.d.repo.previous(job.feed_id, job.transmission_id, job.start)
                result = inherit(prev, job.start, [(f.kind, f.value) for f in a.fragments], cands, params, blocked)
            else:
                result = AttrResult(None, 0.0, None, "none", None, "no_callsign")
        # Defence in depth: a blocked aircraft is never written or published.
        if result.icao24 is not None and result.icao24 in self.d.repo.blocked():
            result = AttrResult(None, result.score, result.margin, "none", result.best_callsign, "blocked")
        self.d.store.upsert_attribution(AttributionRow(
            job.transmission_id, model_version, result.icao24, float(result.score), result.margin, result.method))
        self.d.publisher.publish(topics.ATTRIBUTIONS, job.feed_id, {
            "schema_version": 1,
            "transmission_id": job.transmission_id,
            "feed_id": job.feed_id,
            "icao24": result.icao24,
            "score": round(float(result.score), 4),
            "margin": round(result.margin, 4) if result.margin is not None else None,
            "model_version": model_version,
        }, job.trace_id)
        M_ATTR_SCORE.observe(result.score)
        if result.icao24 is None:
            M_ATTR_NULL.labels(result.reason.split(":")[0] or "unknown").inc()
        log.info("attribution", extra={"icao24": result.icao24, "score": result.score, "margin": result.margin,
                                       "method": result.method, "reason": result.reason,
                                       "best_callsign": result.best_callsign, "model_version": model_version})
        return result

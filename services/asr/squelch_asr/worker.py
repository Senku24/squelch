"""ASR worker entry point: `python -m squelch_asr` (or `squelch-asr`).

Threads:
- main: polls `transmissions.closed`, routes jobs to queues, pauses the consumer when too much is
  in flight, commits offsets (contiguous done per partition) and samples consumer lag.
- stream: newest-first queue -> streaming pass (captions + early attribution) -> final queue.
- final (ASR_FINAL_WORKERS): newest-first queue -> final pass -> marks the message done.
Retriable failures (Postgres/Kafka/S3 blips) back off and retry; permanent ones and messages
that exhaust ASR_MAX_ATTEMPTS go to `transmissions.closed.dlq.<group>`.
"""

from __future__ import annotations

import logging
import signal
import threading
import time
from dataclasses import dataclass
from typing import Any

from .common import metrics
from .common.config import CommonConfig, Env, default_data_path
from .common.logging import log_context, setup_logging
from .common.topics import TRANSMISSIONS_CLOSED
from .pipeline import Job, PermanentError, PipelineConfig, Processor, job_from_message
from .scheduler import NewestFirstQueue

log = logging.getLogger("squelch.asr")

M_QUEUE = metrics.gauge("asr_queue_depth", "Jobs waiting per stage", ("stage",))
M_ERRORS = metrics.counter("asr_errors_total", "Processing failures", ("stage", "kind"))
M_JOBS = metrics.counter("asr_jobs_total", "Jobs finished", ("result",))


@dataclass(frozen=True)
class AsrConfig:
    common: CommonConfig
    group: str
    topic_in: str
    from_start: bool
    engine: str
    model_streaming: str
    model_final: str
    stream_enabled: bool
    device: str
    compute_type: str
    model_dir: str
    stream_beam: int
    final_beam: int
    language: str
    final_workers: int
    max_inflight: int
    max_attempts: int
    retry_backoff_s: float
    fake_transcripts: str
    telephony_csv: str
    flags_ttl_s: float
    voice_shift_s: float
    pipeline: PipelineConfig

    @staticmethod
    def from_env(env: Env | None = None) -> AsrConfig:
        env = env or Env()
        common = CommonConfig.from_env(env, ops_addr_key="ASR_OPS_ADDR", ops_addr_default=":9115")
        engine = env.str("ASR_ENGINE", "faster-whisper")
        if engine not in ("faster-whisper", "fake"):
            from .common.config import ConfigError

            raise ConfigError(f"ASR_ENGINE={engine!r} must be faster-whisper or fake")
        return AsrConfig(
            common=common,
            group=env.str("ASR_GROUP", "asr"),
            topic_in=env.str("ASR_TOPIC_IN", TRANSMISSIONS_CLOSED),
            from_start=env.bool("ASR_FROM_START", False),
            engine=engine,
            model_streaming=env.str("ASR_MODEL_STREAMING", "small.en"),
            model_final=env.str("ASR_MODEL_FINAL", "large-v3"),
            stream_enabled=env.bool("ASR_STREAM_ENABLED", True),
            device=env.str("ASR_DEVICE", "auto"),
            compute_type=env.str("ASR_COMPUTE_TYPE", "auto"),
            model_dir=env.str("ASR_MODEL_DIR", ""),
            stream_beam=env.int("ASR_STREAM_BEAM", 1, min_value=1),
            final_beam=env.int("ASR_FINAL_BEAM", 5, min_value=1),
            language=env.str("ASR_LANGUAGE", "en"),
            final_workers=env.int("ASR_FINAL_WORKERS", 1, min_value=1),
            max_inflight=env.int("ASR_MAX_INFLIGHT", 64, min_value=1),
            max_attempts=env.int("ASR_MAX_ATTEMPTS", 5, min_value=1),
            retry_backoff_s=env.duration("ASR_RETRY_BACKOFF", 1.0),
            fake_transcripts=env.str("ASR_FAKE_TRANSCRIPTS", ""),
            telephony_csv=env.str("TELEPHONY_CSV", default_data_path("telephony.csv")),
            flags_ttl_s=env.duration("FLAGS_TTL", 30.0),
            voice_shift_s=env.duration("VOICE_SHIFT", 8 * 3600.0),
            pipeline=PipelineConfig(
                stream_version=env.str("ASR_STREAM_VERSION", "asr-stream-2026.12"),
                final_version=env.str("ASR_FINAL_VERSION", "asr-final-2026.12"),
                stream_rank=env.int("ASR_STREAM_RANK", 0),
                final_rank=env.int("ASR_FINAL_RANK", 1),
                attr_version=env.str("ATTR_MODEL_VERSION", "attr-2026.12"),
                delayed_after_s=env.duration("ASR_DELAYED_AFTER", 10.0),
                stream_skip_after_s=env.duration("ASR_STREAM_SKIP_AFTER", 30.0),
                attr_min_default=env.float("ATTR_MIN", 0.75, min_value=0.0, max_value=1.0),
                attr_margin_default=env.float("ATTR_MARGIN", 0.20, min_value=0.0, max_value=1.0),
                attr_similar_jw=env.float("ATTR_SIMILAR_JW", 0.90, min_value=0.0, max_value=1.0),
                runway_tolerance_deg=env.float("ATTR_RUNWAY_TOLERANCE_DEG", 20.0, min_value=0.0),
                inherit_window_s=env.duration("ATTR_INHERIT_WINDOW", 6.0),
                voice_enabled=env.bool("VOICE_ENABLED", True),
            ),
        )


class Runner:
    """Queues + worker threads around a Processor. The consumer is optional (tests drive `submit`)."""

    def __init__(self, processor: Processor, *, max_attempts: int = 5, retry_backoff_s: float = 1.0,
                 final_workers: int = 1, on_done: Any = None, dead_letter: Any = None):
        self.p = processor
        self.max_attempts = max_attempts
        self.backoff = retry_backoff_s
        self.stream_q: NewestFirstQueue[Job] = NewestFirstQueue("stream")
        self.final_q: NewestFirstQueue[Job] = NewestFirstQueue("final")
        self.final_workers = final_workers
        self._on_done = on_done or (lambda job: None)
        self._dead_letter = dead_letter or (lambda job, reason: None)
        self._stop = threading.Event()
        self._threads: list[threading.Thread] = []
        self._inflight = 0
        self._lock = threading.Lock()

    @property
    def inflight(self) -> int:
        with self._lock:
            return self._inflight

    def submit(self, job: Job) -> None:
        with self._lock:
            self._inflight += 1
        ok, reason = self.p.wants_stream(job)
        if ok:
            self.stream_q.push(job)
        else:
            from .pipeline import M_SKIPPED

            M_SKIPPED.labels(reason).inc()
            self.final_q.push(job)
        self._gauges()

    def _gauges(self) -> None:
        M_QUEUE.labels("stream").set(len(self.stream_q))
        M_QUEUE.labels("final").set(len(self.final_q))

    def _finish(self, job: Job, result: str) -> None:
        with self._lock:
            self._inflight -= 1
        M_JOBS.labels(result).inc()
        self._on_done(job)
        self._gauges()

    def stream_once(self, timeout: float = 0.5) -> bool:
        job = self.stream_q.pop(timeout)
        if job is None:
            return False
        try:
            self.p.run_stream(job)
        except PermanentError as e:
            M_ERRORS.labels("stream", "permanent").inc()
            self._dead_letter(job, str(e))
            self._finish(job, "dead_letter")
            return True
        except Exception as e:
            # Captions are best-effort: the final pass still runs (and retries if needed).
            M_ERRORS.labels("stream", type(e).__name__).inc()
            with log_context(trace_id=job.trace_id, feed_id=job.feed_id, transmission_id=job.transmission_id):
                log.warning("stream pass failed; continuing with final", extra={"err": str(e)})
        self.final_q.push(job)
        self._gauges()
        return True

    def final_once(self, timeout: float = 0.5) -> bool:
        job = self.final_q.pop(timeout)
        if job is None:
            return False
        try:
            self.p.run_final(job)
            self._finish(job, "ok")
        except PermanentError as e:
            M_ERRORS.labels("final", "permanent").inc()
            self._dead_letter(job, str(e))
            self._finish(job, "dead_letter")
        except Exception as e:
            job.attempts += 1
            M_ERRORS.labels("final", type(e).__name__).inc()
            with log_context(trace_id=job.trace_id, feed_id=job.feed_id, transmission_id=job.transmission_id):
                log.warning("final pass failed", extra={"err": str(e), "attempt": job.attempts})
            if job.attempts >= self.max_attempts:
                self._dead_letter(job, f"failed {job.attempts} times: {e}")
                self._finish(job, "dead_letter")
            else:
                self._stop.wait(min(30.0, self.backoff * (2 ** (job.attempts - 1))))
                self.final_q.push(job)
        return True

    def _loop(self, fn: Any) -> None:
        while not self._stop.is_set():
            try:
                fn(0.5)
            except Exception:  # never let a worker thread die
                log.exception("worker loop error")

    def start(self) -> None:
        if self.p.d.stream_engine is not None:
            self._threads.append(threading.Thread(target=self._loop, args=(self.stream_once,), name="asr-stream",
                                                  daemon=True))
        for i in range(self.final_workers):
            self._threads.append(threading.Thread(target=self._loop, args=(self.final_once,), name=f"asr-final-{i}",
                                                  daemon=True))
        for t in self._threads:
            t.start()

    def stop(self, timeout: float = 10.0) -> None:
        self._stop.set()
        self.stream_q.close()
        self.final_q.close()
        for t in self._threads:
            t.join(timeout)

    def drop_partitions(self, tps: list[tuple[str, int]]) -> None:
        for q in (self.stream_q, self.final_q):
            for _job in q.drop(tps):
                with self._lock:
                    self._inflight -= 1
        self._gauges()


def build(cfg: AsrConfig) -> tuple[Any, ...]:  # pragma: no cover - wires real dependencies
    from .attribution.repo import PgAttributionRepo
    from .audio import decode
    from .common.db import Database
    from .common.flags import Flags, db_loader
    from .common.kafka import KafkaConsumer, KafkaProducer
    from .common.s3 import S3Store
    from .engines import build_engine
    from .engines.whisper import ATC_PROMPT
    from .normalize import CallsignExtractor, load_telephony
    from .pipeline import Deps
    from .store import PgStore
    from .voice import VoiceCache

    c = cfg.common
    db = Database(c.database_url, max_size=4 + cfg.final_workers, application_name="squelch-asr")
    producer = KafkaProducer(c.kafka_brokers, client_id=f"asr-{c.instance_id}")
    objects = S3Store(c.s3_endpoint, c.s3_bucket, c.s3_access_key, c.s3_secret_key, c.s3_region)
    stream_engine = None
    if cfg.stream_enabled:
        stream_engine = build_engine(cfg.engine, cfg.model_streaming, beam_size=cfg.stream_beam, device=cfg.device,
                                     compute_type=cfg.compute_type, model_dir=cfg.model_dir, language=cfg.language,
                                     initial_prompt=None, fake_transcripts=cfg.fake_transcripts or None)
    final_engine = build_engine(cfg.engine, cfg.model_final, beam_size=cfg.final_beam, device=cfg.device,
                                compute_type=cfg.compute_type, model_dir=cfg.model_dir, language=cfg.language,
                                initial_prompt=ATC_PROMPT, fake_transcripts=cfg.fake_transcripts or None)
    deps = Deps(
        store=PgStore(db),
        repo=PgAttributionRepo(db),
        publisher=producer,
        objects=objects,
        stream_engine=stream_engine,
        final_engine=final_engine,
        extractor=CallsignExtractor(load_telephony(cfg.telephony_csv)),
        flags=Flags(db_loader(db), ttl_s=cfg.flags_ttl_s),
        voice=VoiceCache(shift_s=cfg.voice_shift_s) if cfg.pipeline.voice_enabled else None,
        decoder=decode if cfg.engine != "fake" else _maybe_decode,
    )
    processor = Processor(deps, cfg.pipeline)
    holder: dict[str, Any] = {}

    def on_revoke(tps: list[tuple[str, int]]) -> None:
        r = holder.get("runner")
        if r is not None:
            r.drop_partitions(tps)

    consumer = KafkaConsumer(c.kafka_brokers, cfg.group, [cfg.topic_in], from_start=cfg.from_start,
                             producer=producer, on_revoke=on_revoke)
    runner = Runner(processor, max_attempts=cfg.max_attempts, retry_backoff_s=cfg.retry_backoff_s,
                    final_workers=cfg.final_workers,
                    on_done=lambda job: consumer.done(job.msg) if job.msg is not None else None,
                    dead_letter=lambda job, reason: consumer.dead_letter(job.msg, reason) if job.msg else None)
    holder["runner"] = runner
    return db, producer, objects, consumer, runner, final_engine


def _maybe_decode(data: bytes) -> Any:  # pragma: no cover - fake engine path
    """With the fake engine audio is optional: decode for the voice feature when ffmpeg exists."""
    from .audio import DecodeError, decode, ffmpeg_available

    if not ffmpeg_available():
        return None
    try:
        return decode(data)
    except DecodeError:
        return None


def main() -> None:  # pragma: no cover - process entry
    cfg = AsrConfig.from_env()
    setup_logging("asr", cfg.common.log_level)
    from .common.health import Health, serve

    health = Health()
    serve(health, cfg.common.ops_addr)
    db, producer, objects, consumer, runner, final_engine = build(cfg)
    health.add_check("postgres", db.healthy)
    health.add_check("kafka", producer.healthy)  # producers are thread-safe; the consumer is not
    health.add_check("model", final_engine.ready)
    health.start()
    runner.start()
    stop = threading.Event()
    signal.signal(signal.SIGTERM, lambda *_: stop.set())
    signal.signal(signal.SIGINT, lambda *_: stop.set())
    log.info("asr worker started", extra={"group": cfg.group, "topic": cfg.topic_in, "engine": cfg.engine,
                                          "model_streaming": cfg.model_streaming, "model_final": cfg.model_final})
    last_commit = 0.0
    try:
        while not stop.is_set():
            if runner.inflight >= cfg.max_inflight:
                consumer.pause()
            elif consumer.paused and runner.inflight < cfg.max_inflight // 2:
                consumer.resume()
            msg = consumer.poll(0.2)
            if msg is not None:
                try:
                    runner.submit(job_from_message(msg))
                except PermanentError as e:
                    consumer.dead_letter(msg, str(e))
                    consumer.done(msg)
            now = time.monotonic()
            if now - last_commit >= 1.0:
                consumer.commit()
                last_commit = now
            consumer.sample_lag()
    finally:
        log.info("asr worker stopping")
        runner.stop()
        consumer.close()
        producer.flush(10)
        db.close()


if __name__ == "__main__":  # pragma: no cover
    main()

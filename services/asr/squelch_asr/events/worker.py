"""Process wiring: Kafka consumers, the sweeper, health and metrics.

Threads:
- detector:   group `events-detector`, topics transcripts, attributions, positions.fused
- classifier: group `events-classifier`, topic events.candidate (blocking LLM calls live here, so
              a slow model never stalls the 1 Hz positions stream)
- sweeper:    classifies candidates whose message was lost or whose LLM call must be retried
Offsets are committed after a message is handled; a message that fails repeatedly goes to the
dead-letter topic `<topic>.dlq.<group>` (contracts/events.md) and is committed.
"""

from __future__ import annotations

import json
import logging
import signal
import threading
import time
from datetime import UTC, datetime
from typing import Any

from ._infra import KafkaConsumer, KafkaProducer, Metrics, header, log_extra, serve_health, setup_logging
from .classifier import LLMClassifier
from .config import Settings
from .context import AttributionCache, TranscriptCache
from .llm import build_client
from .models import AttributionMsg, PositionMsg, TranscriptMsg
from .pipeline import Classifier, Detector
from .rules import PositionTracker
from .store import PostgresEventStore

log = logging.getLogger("squelch.events")

DETECTOR_TOPICS = ["transcripts", "attributions", "positions.fused"]
CLASSIFIER_TOPICS = ["events.candidate"]
MAX_TRIES = 3


class Worker:
    def __init__(self, s: Settings) -> None:
        self.s = s
        self.stop = threading.Event()
        self.metrics = Metrics()
        self.store = PostgresEventStore(s.database_url, s.nearest_airport_km)
        self.producer = KafkaProducer(s.kafka_brokers)
        self.tracker = PositionTracker(elevation_ft=self.store.elevation_ft)
        self.transcripts = TranscriptCache()
        client = build_client(s.llm)
        llm = LLMClassifier(client, self.metrics, s.min_confidence, s.banter_min_humour) if client else None
        if llm is None:
            log.warning("LLM_API_KEY not set: rules-only classification (dev mode)", extra=log_extra())
        self.detector = Detector(
            self.store, self._publish, s, self.metrics, self.tracker, self.transcripts, AttributionCache()
        )
        self.classifier = Classifier(self.store, s, self.metrics, llm, self.tracker, self.transcripts)
        self._consumers: list[KafkaConsumer] = []
        self._threads: list[threading.Thread] = []

    def _publish(self, topic: str, key: str, value: dict[str, Any], trace_id: str | None) -> None:
        self.producer.produce(topic, key, value, trace_id)

    # ----- loops -----

    def _consume(self, group: str, topics: list[str], handle: Any) -> None:
        c = KafkaConsumer(self.s.kafka_brokers, group, topics)
        self._consumers.append(c)
        last_lag = 0.0
        try:
            while not self.stop.is_set():
                try:
                    msg = c.poll(1.0)
                except RuntimeError:
                    log.warning("poll failed", exc_info=True, extra=log_extra(group=group))
                    time.sleep(1)
                    continue
                if time.monotonic() - last_lag > 15:
                    last_lag = time.monotonic()
                    lag = c.lag()
                    for t in topics:
                        self.metrics.lag.labels(group=group, topic=t).set(lag.get(t, 0))
                if msg is None:
                    continue
                self._handle_with_retry(c, group, msg, handle)
        finally:
            c.close()

    def _handle_with_retry(self, c: KafkaConsumer, group: str, msg: Any, handle: Any) -> None:
        topic = msg.topic()
        trace_id = header(msg.headers(), "trace_id")
        for attempt in range(1, MAX_TRIES + 1):
            try:
                payload = json.loads(msg.value())
                handle(topic, payload, trace_id, msg)
                self.metrics.messages.labels(topic=topic, result="ok").inc()
                break
            except (ValueError, KeyError, TypeError) as e:
                # Malformed payload: retrying will not help.
                self._dead_letter(group, msg, str(e), trace_id)
                break
            except Exception as e:  # noqa: BLE001 - transient (DB, broker): retry, then DLQ
                if attempt == MAX_TRIES or self.stop.is_set():
                    log.error("handler failed", exc_info=True, extra=log_extra(trace_id=trace_id, topic=topic, group=group))
                    self._dead_letter(group, msg, str(e), trace_id)
                    break
                time.sleep(0.5 * 2 ** (attempt - 1))
        c.commit(msg)

    def _dead_letter(self, group: str, msg: Any, err: str, trace_id: str | None) -> None:
        self.metrics.messages.labels(topic=msg.topic(), result="dlq").inc()
        try:
            body = json.loads(msg.value())
        except ValueError:
            body = {"raw": msg.value().decode(errors="replace")}
        key = msg.key().decode() if msg.key() else ""
        self.producer.produce(f"{msg.topic()}.dlq.{group}", key, {"error": err[:500], "payload": body}, trace_id)

    def _detect(self, topic: str, p: dict[str, Any], trace_id: str | None, msg: Any) -> None:
        if topic == "transcripts":
            ts_type, ts_ms = msg.timestamp()
            fallback = datetime.fromtimestamp(ts_ms / 1000, tz=UTC) if ts_ms and ts_ms > 0 else None
            self.detector.on_transcript(TranscriptMsg.from_payload(p), trace_id, fallback)
        elif topic == "attributions":
            self.detector.on_attribution(AttributionMsg.from_payload(p))
        elif topic == "positions.fused":
            self.detector.on_position(PositionMsg.from_payload(p), trace_id)

    def _classify(self, _topic: str, p: dict[str, Any], trace_id: str | None, _msg: Any) -> None:
        self.classifier.handle(str(p["dedupe_key"]), trace_id=trace_id)

    def _sweep_loop(self) -> None:
        while not self.stop.wait(self.s.sweep_every.total_seconds()):
            try:
                self.classifier.sweep()
                self.tracker.prune(datetime.now(UTC))
            except Exception:  # noqa: BLE001 - keep sweeping
                log.warning("sweep failed", exc_info=True, extra=log_extra())

    def ready(self) -> bool:
        alive = all(t.is_alive() for t in self._threads)
        return alive and self.store.ping()

    def run(self) -> None:
        serve_health(self.s.metrics_addr, self.ready, self.metrics)
        specs = [
            ("detector", lambda: self._consume(self.s.detector_group, DETECTOR_TOPICS, self._detect)),
            ("classifier", lambda: self._consume(self.s.classifier_group, CLASSIFIER_TOPICS, self._classify)),
            ("sweeper", self._sweep_loop),
        ]
        for name, fn in specs:
            t = threading.Thread(target=fn, name=name, daemon=True)
            t.start()
            self._threads.append(t)
        log.info("event worker started", extra=log_extra(llm=self.s.llm.model if self.s.llm.enabled else "rules-only"))
        self.stop.wait()
        for t in self._threads:
            t.join(timeout=10)
        self.producer.close()
        self.store.close()


def main() -> None:
    s = Settings.from_env()
    setup_logging(s.log_level)
    if not s.database_url:
        raise SystemExit("DATABASE_URL is required")
    w = Worker(s)

    def _stop(*_a: Any) -> None:
        w.stop.set()

    signal.signal(signal.SIGTERM, _stop)
    signal.signal(signal.SIGINT, _stop)
    w.run()

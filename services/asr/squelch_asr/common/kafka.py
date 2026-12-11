"""Kafka (Redpanda) consumer/producer wrappers with trace_id header propagation.

- At-least-once: offsets are committed only once a message (and every earlier one in its
  partition) is done. Messages may finish out of order (newest-first scheduling), so an
  `OffsetTracker` commits the highest contiguous completed offset per partition.
- Every produced record carries the `trace_id` header of the message that caused it
  (contracts/events.md: one trace per transmission, minted at the edge).
- Poison messages (bad JSON, schema violations, repeated failures) go to `<topic>.dlq.<group>`.

confluent_kafka is imported lazily so the pure parts (tracker, Message) test without it.
"""

from __future__ import annotations

import json
import logging
import threading
import time
from collections.abc import Callable, Iterable
from dataclasses import dataclass, field
from typing import Any, Protocol

from . import metrics

log = logging.getLogger("squelch.kafka")

TRACE_HEADER = "trace_id"


@dataclass(frozen=True)
class Message:
    topic: str
    partition: int
    offset: int
    key: str | None
    value: dict[str, Any]
    headers: dict[str, str] = field(default_factory=dict)
    timestamp_ms: int = 0

    @property
    def trace_id(self) -> str | None:
        return self.headers.get(TRACE_HEADER)

    @property
    def tp(self) -> tuple[str, int]:
        return (self.topic, self.partition)


class Publisher(Protocol):
    def publish(self, topic: str, key: str, value: dict[str, Any], trace_id: str | None = None) -> None: ...

    def flush(self, timeout: float = 5.0) -> int: ...


class OffsetTracker:
    """Tracks in-flight offsets per partition and yields what is safe to commit.

    `add` when a message is taken from the consumer; `done` when it is fully processed (or
    dead-lettered). `committable()` returns {tp: next_offset_to_read} for partitions whose lowest
    pending offset advanced since the last commit.
    """

    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._pending: dict[tuple[str, int], set[int]] = {}
        self._done: dict[tuple[str, int], set[int]] = {}
        self._highest: dict[tuple[str, int], int] = {}
        self._committed: dict[tuple[str, int], int] = {}

    def add(self, tp: tuple[str, int], offset: int) -> None:
        with self._lock:
            self._pending.setdefault(tp, set()).add(offset)
            self._highest[tp] = max(self._highest.get(tp, -1), offset)
            # The first offset seen is where the group already stands: nothing to commit below it.
            self._committed.setdefault(tp, offset)

    def done(self, tp: tuple[str, int], offset: int) -> None:
        with self._lock:
            pend = self._pending.get(tp)
            if pend is None or offset not in pend:
                return  # revoked partition or duplicate completion
            pend.discard(offset)
            self._done.setdefault(tp, set()).add(offset)

    def in_flight(self) -> int:
        with self._lock:
            return sum(len(p) for p in self._pending.values())

    def committable(self) -> dict[tuple[str, int], int]:
        out: dict[tuple[str, int], int] = {}
        with self._lock:
            for tp, done in self._done.items():
                pend = self._pending.get(tp, set())
                low_pending = min(pend) if pend else None
                if low_pending is None:
                    nxt = self._highest.get(tp, -1) + 1
                else:
                    nxt = low_pending
                # Forget completed offsets below the commit point.
                self._done[tp] = {o for o in done if o >= nxt}
                if nxt > self._committed.get(tp, -1):
                    self._committed[tp] = nxt
                    out[tp] = nxt
        return out

    def committed(self, tp: tuple[str, int]) -> int | None:
        with self._lock:
            return self._committed.get(tp)

    def revoke(self, tps: Iterable[tuple[str, int]]) -> None:
        with self._lock:
            for tp in tps:
                self._pending.pop(tp, None)
                self._done.pop(tp, None)
                self._highest.pop(tp, None)
                self._committed.pop(tp, None)


def encode(value: dict[str, Any]) -> bytes:
    return json.dumps(value, separators=(",", ":"), ensure_ascii=False).encode()


def decode_headers(raw: list[tuple[str, bytes | None]] | None) -> dict[str, str]:
    out: dict[str, str] = {}
    for k, v in raw or []:
        if v is not None:
            out[k] = v.decode(errors="replace")
    return out


class KafkaProducer:
    """Thread-safe JSON producer (idempotent, acks=all)."""

    def __init__(self, brokers: str, client_id: str = "squelch-asr", **overrides: Any):
        from confluent_kafka import Producer  # lazy

        conf = {
            "bootstrap.servers": brokers,
            "client.id": client_id,
            "enable.idempotence": True,
            "acks": "all",
            "linger.ms": 5,
            "compression.type": "lz4",
            "message.timeout.ms": 30000,
        }
        conf.update(overrides)
        self._p = Producer(conf)
        self._errors = metrics.counter("asr_produce_errors_total", "Produce delivery failures", ("topic",))

    def _on_delivery(self, err: Any, msg: Any) -> None:
        if err is not None:
            self._errors.labels(msg.topic()).inc()
            log.error("kafka delivery failed", extra={"topic": msg.topic(), "err": str(err)})

    def publish(self, topic: str, key: str, value: dict[str, Any], trace_id: str | None = None) -> None:
        headers = [(TRACE_HEADER, trace_id.encode())] if trace_id else None
        while True:
            try:
                self._p.produce(topic, key=key.encode(), value=encode(value), headers=headers,
                                on_delivery=self._on_delivery)
                break
            except BufferError:
                self._p.poll(0.1)  # local queue full: serve callbacks, retry
        self._p.poll(0)

    def flush(self, timeout: float = 5.0) -> int:
        return self._p.flush(timeout)

    def healthy(self, timeout: float = 2.0) -> bool:
        try:
            self._p.list_topics(timeout=timeout)
            return True
        except Exception:
            return False


class KafkaConsumer:
    """Manual-commit JSON consumer. Use from ONE thread (confluent consumers are not thread-safe)."""

    def __init__(self, brokers: str, group: str, topics: list[str], *, from_start: bool = False,
                 producer: Publisher | None = None, on_revoke: Callable[[list[tuple[str, int]]], None] | None = None,
                 **overrides: Any):
        from confluent_kafka import Consumer  # lazy

        self.group = group
        self.topics = topics
        self.tracker = OffsetTracker()
        self._producer = producer
        self._user_on_revoke = on_revoke
        conf = {
            "bootstrap.servers": brokers,
            "group.id": group,
            "enable.auto.commit": False,
            "auto.offset.reset": "earliest" if from_start else "latest",
            "partition.assignment.strategy": "cooperative-sticky",
            "max.poll.interval.ms": 600000,
            "session.timeout.ms": 30000,
        }
        conf.update(overrides)
        self._c = Consumer(conf)
        self._c.subscribe(topics, on_assign=self._on_assign, on_revoke=self._on_revoke, on_lost=self._on_revoke)
        self._assigned: set[tuple[str, int]] = set()
        self._paused = False
        self._lag = metrics.consumer_lag()
        self._last_lag = 0.0

    # -- rebalance --
    def _on_assign(self, consumer: Any, partitions: list[Any]) -> None:
        for p in partitions:
            self._assigned.add((p.topic, p.partition))
        if self._paused:
            consumer.pause(partitions)
        log.info("partitions assigned", extra={"partitions": [f"{p.topic}/{p.partition}" for p in partitions]})

    def _on_revoke(self, consumer: Any, partitions: list[Any]) -> None:
        tps = [(p.topic, p.partition) for p in partitions]
        self.commit()  # best effort: whatever finished before losing the partitions
        for tp in tps:
            self._assigned.discard(tp)
        self.tracker.revoke(tps)
        if self._user_on_revoke:
            self._user_on_revoke(tps)
        log.info("partitions revoked", extra={"partitions": [f"{t}/{p}" for t, p in tps]})

    # -- consumption --
    def poll(self, timeout: float = 0.5) -> Message | None:
        m = self._c.poll(timeout)
        if m is None:
            return None
        if m.error():
            log.warning("kafka consumer error", extra={"err": str(m.error())})
            return None
        tp = (m.topic(), m.partition())
        self.tracker.add(tp, m.offset())
        headers = decode_headers(m.headers())
        try:
            value = json.loads(m.value() or b"null")
            if not isinstance(value, dict):
                raise ValueError("payload is not a JSON object")
        except Exception as e:
            self.dead_letter_raw(m.topic(), m.key(), m.value(), headers, f"bad json: {e}")
            self.tracker.done(tp, m.offset())
            return None
        _, ts = m.timestamp()
        key = m.key().decode(errors="replace") if m.key() else None
        return Message(m.topic(), m.partition(), m.offset(), key, value, headers, ts or 0)

    def done(self, msg: Message) -> None:
        self.tracker.done(msg.tp, msg.offset)

    def commit(self) -> None:
        from confluent_kafka import TopicPartition  # lazy

        offs = self.tracker.committable()
        if not offs:
            return
        tps = [TopicPartition(t, p, o) for (t, p), o in offs.items() if (t, p) in self._assigned]
        if not tps:
            return
        try:
            self._c.commit(offsets=tps, asynchronous=False)
        except Exception as e:  # pragma: no cover - broker dependent
            log.warning("offset commit failed", extra={"err": str(e)})

    def pause(self) -> None:
        if self._paused:
            return
        from confluent_kafka import TopicPartition

        self._c.pause([TopicPartition(t, p) for t, p in self._assigned])
        self._paused = True

    def resume(self) -> None:
        if not self._paused:
            return
        from confluent_kafka import TopicPartition

        self._c.resume([TopicPartition(t, p) for t, p in self._assigned])
        self._paused = False

    @property
    def paused(self) -> bool:
        return self._paused

    def sample_lag(self, every_s: float = 15.0) -> dict[str, int]:
        """Update consumer_lag_messages{group,topic}: log end minus the committed/next offset."""
        now = time.monotonic()
        if now - self._last_lag < every_s:
            return {}
        self._last_lag = now
        from confluent_kafka import TopicPartition

        per_topic: dict[str, int] = {t: 0 for t in self.topics}
        for t, p in list(self._assigned):
            try:
                _, high = self._c.get_watermark_offsets(TopicPartition(t, p), timeout=2.0)
                committed = self.tracker.committed((t, p))
                if committed is None:
                    pos = self._c.position([TopicPartition(t, p)])[0].offset
                    committed = pos if pos >= 0 else high
                per_topic[t] = per_topic.get(t, 0) + max(0, high - committed)
            except Exception:  # pragma: no cover - broker dependent
                continue
        for t, lag in per_topic.items():
            self._lag.labels(self.group, t).set(lag)
        return per_topic

    def healthy(self, timeout: float = 2.0) -> bool:
        try:
            self._c.list_topics(timeout=timeout)
            return True
        except Exception:
            return False

    # -- dead letters --
    def dead_letter(self, msg: Message, reason: str) -> None:
        self.dead_letter_raw(msg.topic, msg.key.encode() if msg.key else None, encode(msg.value), msg.headers, reason)

    def dead_letter_raw(self, topic: str, key: bytes | None, value: bytes | None, headers: dict[str, str],
                        reason: str) -> None:
        dlq = f"{topic}.dlq.{self.group}"
        metrics.dlq_total().labels(topic).inc()
        log.error("message dead-lettered", extra={"topic": topic, "dlq": dlq, "reason": reason})
        if self._producer is None:
            return
        body = {
            "schema_version": 1,
            "reason": reason,
            "original_topic": topic,
            "original_key": key.decode(errors="replace") if key else None,
            "original_value": (value or b"").decode(errors="replace"),
            "failed_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        }
        self._producer.publish(dlq, body["original_key"] or "", body, headers.get(TRACE_HEADER))

    def close(self) -> None:
        try:
            self.commit()
        finally:
            self._c.close()

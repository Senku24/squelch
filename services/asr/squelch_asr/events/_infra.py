"""Small self-contained infrastructure for the event worker: JSON logs, Prometheus metrics, the
health/metrics HTTP server and thin Kafka wrappers.

Kept inside the events package (not squelch_asr.common) so this worker has no import-time
dependency on the ASR worker's helpers. Heavy dependencies (prometheus_client, confluent_kafka)
are imported lazily so the pure logic and its unit tests run without them.
"""

from __future__ import annotations

import json
import logging
import sys
import threading
import time
from collections.abc import Callable, Iterable
from datetime import UTC, datetime
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any

COMPONENT = "events"

# ---------- logging ----------

_LOG_FIELDS = ("trace_id", "feed_id", "transmission_id", "event_id", "dedupe_key", "component", "latency_ms")


class JsonFormatter(logging.Formatter):
    """One JSON object per line with the fields docs/BACKEND.md §7 asks for."""

    def format(self, record: logging.LogRecord) -> str:
        out: dict[str, Any] = {
            "ts": datetime.fromtimestamp(record.created, tz=UTC).isoformat(timespec="milliseconds"),
            "level": record.levelname.lower(),
            "msg": record.getMessage(),
            "logger": record.name,
            "component": getattr(record, "component", COMPONENT),
        }
        for k in _LOG_FIELDS:
            v = getattr(record, k, None)
            if v is not None:
                out[k] = v
        extra = getattr(record, "fields", None)
        if isinstance(extra, dict):
            for k, v in extra.items():
                out.setdefault(k, v)
        if record.exc_info:
            out["exc"] = self.formatException(record.exc_info)
        return json.dumps(out, default=str)


def setup_logging(level: str = "INFO") -> None:
    h = logging.StreamHandler(sys.stdout)
    h.setFormatter(JsonFormatter())
    root = logging.getLogger()
    root.handlers[:] = [h]
    root.setLevel(level.upper())


def log_extra(**kw: Any) -> dict[str, Any]:
    """`logger.info("...", extra=log_extra(trace_id=..., feed_id=...))`."""
    known = {k: v for k, v in kw.items() if k in _LOG_FIELDS and v is not None}
    rest = {k: v for k, v in kw.items() if k not in _LOG_FIELDS and v is not None}
    if rest:
        known["fields"] = rest
    known.setdefault("component", COMPONENT)
    return known


# ---------- metrics ----------


class _Noop:
    def labels(self, *_a: Any, **_k: Any) -> _Noop:
        return self

    def inc(self, *_a: Any) -> None: ...

    def set(self, *_a: Any) -> None: ...

    def observe(self, *_a: Any) -> None: ...


class Metrics:
    """The worker's metrics (docs/BACKEND.md §7). No-ops when prometheus_client is absent."""

    def __init__(self, registry: Any | None = None) -> None:
        try:
            import prometheus_client as pc
        except ImportError:  # pragma: no cover - exercised only without the dependency
            self.available = False
            self.registry = None
            n = _Noop()
            self.candidates = self.confirmed = self.llm_calls = self.llm_latency = n
            self.lag = self.messages = self.published = self.rejected = n
            return
        self.available = True
        self.registry = registry or pc.REGISTRY
        r = self.registry
        self.candidates = pc.Counter("events_candidates_total", "Rule-stage candidates", ["type"], registry=r)
        self.confirmed = pc.Counter(
            "events_confirmed_total", "Candidates confirmed by the classifier", ["type"], registry=r
        )
        self.rejected = pc.Counter(
            "events_rejected_total", "Candidates rejected by the classifier", ["type"], registry=r
        )
        self.published = pc.Counter(
            "events_published_total", "Events auto-published by the worker", ["type"], registry=r
        )
        self.llm_calls = pc.Counter("llm_calls_total", "LLM classifier calls", ["result"], registry=r)
        self.llm_latency = pc.Histogram(
            "llm_latency_seconds",
            "LLM classifier call latency",
            buckets=(0.25, 0.5, 1, 2, 4, 8, 16, 32),
            registry=r,
        )
        self.lag = pc.Gauge("consumer_lag_messages", "Consumer lag", ["group", "topic"], registry=r)
        self.messages = pc.Counter("events_messages_total", "Messages consumed", ["topic", "result"], registry=r)

    def render(self) -> tuple[bytes, str]:
        if not self.available:
            return b"", "text/plain"
        import prometheus_client as pc

        return pc.generate_latest(self.registry), pc.CONTENT_TYPE_LATEST


# ---------- health server ----------


def serve_health(addr: str, ready: Callable[[], bool], metrics: Metrics) -> ThreadingHTTPServer:
    """/healthz (liveness), /readyz (dependencies), /metrics on `addr` (":9116")."""
    host, _, port = addr.rpartition(":")

    class Handler(BaseHTTPRequestHandler):
        def do_GET(self) -> None:
            if self.path == "/healthz":
                self._send(200, b"ok", "text/plain")
            elif self.path == "/readyz":
                ok = False
                try:
                    ok = ready()
                except Exception:  # noqa: BLE001 - readiness must not crash the server
                    ok = False
                self._send(200 if ok else 503, b"ready" if ok else b"not ready", "text/plain")
            elif self.path == "/metrics":
                body, ctype = metrics.render()
                self._send(200, body, ctype)
            else:
                self._send(404, b"not found", "text/plain")

        def _send(self, code: int, body: bytes, ctype: str) -> None:
            self.send_response(code)
            self.send_header("Content-Type", ctype)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *_a: Any) -> None:  # silence default stderr access log
            return

    srv = ThreadingHTTPServer((host or "0.0.0.0", int(port)), Handler)
    threading.Thread(target=srv.serve_forever, name="health", daemon=True).start()
    return srv


# ---------- Kafka ----------


def header(headers: Iterable[tuple[str, bytes | str | None]] | None, name: str) -> str | None:
    for k, v in headers or ():
        if k == name and v is not None:
            return v.decode() if isinstance(v, bytes) else str(v)
    return None


class KafkaProducer:
    """At-least-once JSON producer (idempotent producer, acks=all)."""

    def __init__(self, brokers: str, client_id: str = "squelch-events") -> None:
        from confluent_kafka import Producer

        self._p = Producer(
            {
                "bootstrap.servers": brokers,
                "client.id": client_id,
                "enable.idempotence": True,
                "acks": "all",
                "linger.ms": 5,
            }
        )

    def produce(self, topic: str, key: str, value: dict[str, Any], trace_id: str | None = None) -> None:
        errs: list[Any] = []

        def cb(err: Any, _msg: Any) -> None:
            if err is not None:
                errs.append(err)

        headers = [("trace_id", trace_id.encode())] if trace_id else None
        self._p.produce(topic, key=key.encode(), value=json.dumps(value).encode(), headers=headers, on_delivery=cb)
        self._p.flush(10)
        if errs:
            raise RuntimeError(f"produce {topic} failed: {errs[0]}")

    def close(self) -> None:
        self._p.flush(10)


class KafkaConsumer:
    """Manual-commit consumer. The caller commits after a message is fully handled."""

    def __init__(self, brokers: str, group: str, topics: list[str]) -> None:
        from confluent_kafka import Consumer

        self.group = group
        self.topics = topics
        self._c = Consumer(
            {
                "bootstrap.servers": brokers,
                "group.id": group,
                "enable.auto.commit": False,
                "auto.offset.reset": "earliest",
                "partition.assignment.strategy": "cooperative-sticky",
            }
        )
        self._c.subscribe(topics)
        self.last_poll = time.monotonic()

    def poll(self, timeout: float = 1.0) -> Any | None:
        self.last_poll = time.monotonic()
        msg = self._c.poll(timeout)
        if msg is None:
            return None
        if msg.error():
            from confluent_kafka import KafkaError

            if msg.error().code() == KafkaError._PARTITION_EOF:
                return None
            raise RuntimeError(f"consume error: {msg.error()}")
        return msg

    def commit(self, msg: Any) -> None:
        self._c.commit(message=msg, asynchronous=False)

    def lag(self) -> dict[str, int]:
        """Messages behind the high watermark per topic, over assigned partitions."""
        out: dict[str, int] = {}
        try:
            parts = self._c.assignment()
            if not parts:
                return out
            positions = self._c.position(parts)
            for tp in positions:
                _lo, hi = self._c.get_watermark_offsets(tp, timeout=2, cached=False)
                pos = tp.offset if tp.offset >= 0 else hi
                out[tp.topic] = out.get(tp.topic, 0) + max(0, hi - pos)
        except Exception:  # noqa: BLE001 - lag is best effort
            return out
        return out

    def close(self) -> None:
        self._c.close()

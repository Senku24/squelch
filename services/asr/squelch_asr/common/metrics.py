"""Prometheus metrics shared by the Python workers.

prometheus_client is imported lazily; without it every metric is a no-op so pure-logic tests run
without the dependency. Names follow docs/BACKEND.md §7.
"""

from __future__ import annotations

import threading
from typing import Any

try:  # pragma: no cover - exercised implicitly
    import prometheus_client as _prom
except Exception:  # pragma: no cover
    _prom = None


class _Noop:
    def labels(self, *a: Any, **k: Any) -> _Noop:
        return self

    def inc(self, *a: Any, **k: Any) -> None:
        pass

    def dec(self, *a: Any, **k: Any) -> None:
        pass

    def set(self, *a: Any, **k: Any) -> None:
        pass

    def observe(self, *a: Any, **k: Any) -> None:
        pass


_lock = threading.Lock()
_cache: dict[str, Any] = {}


def _get(kind: str, name: str, doc: str, labels: tuple[str, ...] = (), **kw: Any) -> Any:
    if _prom is None:
        return _Noop()
    with _lock:
        m = _cache.get(name)
        if m is None:
            cls = {"counter": _prom.Counter, "gauge": _prom.Gauge, "histogram": _prom.Histogram}[kind]
            m = cls(name, doc, labels, **kw)
            _cache[name] = m
        return m


def counter(name: str, doc: str, labels: tuple[str, ...] = ()) -> Any:
    return _get("counter", name, doc, labels)


def gauge(name: str, doc: str, labels: tuple[str, ...] = ()) -> Any:
    return _get("gauge", name, doc, labels)


def histogram(name: str, doc: str, labels: tuple[str, ...] = (), buckets: tuple[float, ...] | None = None) -> Any:
    kw = {"buckets": buckets} if buckets else {}
    return _get("histogram", name, doc, labels, **kw)


def exposition() -> tuple[bytes, str]:
    if _prom is None:
        return b"# prometheus_client not installed\n", "text/plain; version=0.0.4"
    return _prom.generate_latest(), _prom.CONTENT_TYPE_LATEST


# ---- shared metric families (BACKEND §7) ----
LATENCY_BUCKETS = (0.1, 0.25, 0.5, 0.75, 1.0, 1.25, 1.5, 2.0, 3.0, 5.0, 10.0, 30.0, 60.0)


def consumer_lag() -> Any:
    return gauge("consumer_lag_messages", "Messages between the group's position and the log end", ("group", "topic"))


def messages_total() -> Any:
    return counter("asr_messages_total", "Topic messages handled by result", ("topic", "result"))


def dlq_total() -> Any:
    return counter("asr_dlq_total", "Messages sent to a dead-letter topic", ("topic",))

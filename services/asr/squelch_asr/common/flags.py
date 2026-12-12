"""Feature flags / thresholds from the `flag` table with a short TTL cache.

Thresholds (e.g. `attr_min`, `attr_margin`) are tuned without a deploy (docs/BUSINESS_LOGIC.md).
If Postgres is unreachable the last good value (or the configured default) is used.
"""

from __future__ import annotations

import json
import logging
import threading
import time
from collections.abc import Callable
from typing import Any

log = logging.getLogger("squelch.flags")

Loader = Callable[[], dict[str, Any]]


def db_loader(db: Any) -> Loader:
    def load() -> dict[str, Any]:
        out: dict[str, Any] = {}
        # value::text so every flag (including JSON strings like "medium") decodes the same way;
        # psycopg would otherwise hand back an already-decoded str that json.loads rejects.
        for key, value in db.fetchall("SELECT key, value::text FROM flag"):
            out[key] = json.loads(value)
        return out

    return load


class Flags:
    def __init__(self, loader: Loader | None, ttl_s: float = 30.0, clock: Callable[[], float] = time.monotonic):
        self._loader = loader
        self._ttl = ttl_s
        self._clock = clock
        self._values: dict[str, Any] = {}
        self._loaded_at: float | None = None
        self._lock = threading.Lock()

    def _refresh(self) -> None:
        if self._loader is None:
            return
        now = self._clock()
        if self._loaded_at is not None and now - self._loaded_at < self._ttl:
            return
        try:
            vals = self._loader()
            self._values = vals
        except Exception as e:
            log.warning("flag reload failed; keeping last values", extra={"err": str(e)})
        self._loaded_at = now

    def get(self, key: str, default: Any = None) -> Any:
        with self._lock:
            self._refresh()
            return self._values.get(key, default)

    def number(self, key: str, default: float) -> float:
        v = self.get(key, default)
        try:
            return float(v)
        except (TypeError, ValueError):
            return default

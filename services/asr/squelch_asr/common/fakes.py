"""In-memory fakes for unit tests of any Python worker (no Kafka, no network)."""

from __future__ import annotations

import threading
from dataclasses import dataclass
from typing import Any

from .topics import validate


@dataclass
class Published:
    topic: str
    key: str
    value: dict[str, Any]
    trace_id: str | None


class FakePublisher:
    """Records published messages and validates them against the topic contracts."""

    def __init__(self, *, validate_payloads: bool = True, fail_topics: set[str] | None = None):
        self.messages: list[Published] = []
        self._validate = validate_payloads
        self._fail = fail_topics or set()
        self._lock = threading.Lock()

    def publish(self, topic: str, key: str, value: dict[str, Any], trace_id: str | None = None) -> None:
        if topic in self._fail:
            raise RuntimeError(f"broker down for {topic}")
        if self._validate:
            validate(topic, value)
        with self._lock:
            self.messages.append(Published(topic, key, value, trace_id))

    def flush(self, timeout: float = 5.0) -> int:
        return 0

    def on(self, topic: str) -> list[Published]:
        return [m for m in self.messages if m.topic == topic]

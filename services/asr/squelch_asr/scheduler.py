"""Newest-first job queues (docs/BACKEND.md §4, ASR backlog: "newest first, backlog later").

Priority: live before backfill, then the most recently ended transmission first. Under backlog the
freshest captions go out while older work drains behind them.
"""

from __future__ import annotations

import heapq
import itertools
import threading
from collections.abc import Iterable
from typing import Any, Generic, TypeVar

T = TypeVar("T")


def priority(job: Any) -> tuple[int, float]:
    """Smaller sorts first: live (0) before backfill (1), then newest end time first."""
    return (0 if getattr(job, "source", "live") == "live" else 1, -float(job.end_epoch))


class NewestFirstQueue(Generic[T]):
    def __init__(self, name: str):
        self.name = name
        self._heap: list[tuple[tuple[int, float], int, T]] = []
        self._seq = itertools.count()
        self._cv = threading.Condition()
        self._closed = False

    def push(self, job: T) -> None:
        with self._cv:
            heapq.heappush(self._heap, (priority(job), next(self._seq), job))
            self._cv.notify()

    def pop(self, timeout: float | None = None) -> T | None:
        with self._cv:
            if not self._heap and not self._closed:
                self._cv.wait(timeout)
            if not self._heap:
                return None
            return heapq.heappop(self._heap)[2]

    def __len__(self) -> int:
        with self._cv:
            return len(self._heap)

    def drop(self, tps: Iterable[tuple[str, int]]) -> list[T]:
        """Remove jobs whose source message is from revoked partitions; returns the dropped jobs."""
        tpset = set(tps)
        with self._cv:
            keep, dropped = [], []
            for item in self._heap:
                msg = getattr(item[2], "msg", None)
                (dropped if msg is not None and msg.tp in tpset else keep).append(item)
            heapq.heapify(keep)
            self._heap = keep
            return [d[2] for d in dropped]

    def close(self) -> None:
        with self._cv:
            self._closed = True
            self._cv.notify_all()

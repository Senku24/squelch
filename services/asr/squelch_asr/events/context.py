"""Recent-transcript cache shared by the detector (writer) and classifier (reader) threads, so the
±3 minute window is available even before (or without) the ASR worker's database writes."""

from __future__ import annotations

import threading
from collections import OrderedDict, deque
from datetime import datetime, timedelta

from .classifier import WindowLine

KEEP = timedelta(minutes=15)


class TranscriptCache:
    def __init__(self, keep: timedelta = KEEP, max_per_feed: int = 2000) -> None:
        self._keep = keep
        self._max = max_per_feed
        self._feeds: dict[str, deque[WindowLine]] = {}
        self._lock = threading.Lock()

    def add(self, feed_id: str, line: WindowLine) -> None:
        with self._lock:
            d = self._feeds.setdefault(feed_id, deque(maxlen=self._max))
            if any(x.transmission_id == line.transmission_id for x in d):
                # A higher-ranked transcript for the same transmission replaces the old text.
                d2 = deque((line if x.transmission_id == line.transmission_id else x for x in d), maxlen=self._max)
                self._feeds[feed_id] = d2
                return
            d.append(line)
            while d and line.start_ts - d[0].start_ts > self._keep:
                d.popleft()

    def window(self, feed_ids: list[str], start: datetime, end: datetime) -> list[WindowLine]:
        with self._lock:
            out = [ln for f in feed_ids for ln in self._feeds.get(f, ()) if start <= ln.start_ts <= end]
        return sorted(out, key=lambda ln: ln.start_ts)


def merge_lines(*sources: list[WindowLine]) -> list[WindowLine]:
    """Union by transmission id (later sources win), ordered by start time."""
    by_id: dict[str, WindowLine] = {}
    for src in sources:
        for ln in src:
            by_id[ln.transmission_id] = ln
    return sorted(by_id.values(), key=lambda ln: ln.start_ts)


class AttributionCache:
    """Last attribution per transmission (bounded LRU). `None` values are kept: unsure means no
    aircraft, never a guess."""

    def __init__(self, size: int = 20_000) -> None:
        self._d: OrderedDict[str, str | None] = OrderedDict()
        self._size = size
        self._lock = threading.Lock()

    def put(self, transmission_id: str, icao24: str | None) -> None:
        with self._lock:
            self._d[transmission_id] = icao24
            self._d.move_to_end(transmission_id)
            while len(self._d) > self._size:
                self._d.popitem(last=False)

    def get(self, transmission_id: str) -> tuple[bool, str | None]:
        with self._lock:
            if transmission_id in self._d:
                return True, self._d[transmission_id]
        return False, None

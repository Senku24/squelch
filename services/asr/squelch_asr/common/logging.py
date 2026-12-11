"""Structured JSON logs (docs/BACKEND.md §7).

Every line carries `component` plus, when known, `trace_id`, `feed_id`, `transmission_id`,
`user_hash` and `latency_ms`. Context fields are bound per message with `log_context(...)` and
travel through contextvars, so helpers deep in the pipeline log with the right ids.
"""

from __future__ import annotations

import contextlib
import contextvars
import json
import logging
import sys
import time
from collections.abc import Iterator
from typing import Any

_CONTEXT: contextvars.ContextVar[dict[str, Any]] = contextvars.ContextVar("squelch_log_ctx", default={})  # noqa: B039

STANDARD_FIELDS = ("trace_id", "feed_id", "transmission_id", "user_hash", "component", "latency_ms")
_RESERVED = set(vars(logging.LogRecord("x", 0, "x", 0, "", None, None))) | {"message", "asctime"}


class JsonFormatter(logging.Formatter):
    def __init__(self, component: str):
        super().__init__()
        self.component = component

    def format(self, record: logging.LogRecord) -> str:
        out: dict[str, Any] = {
            "ts": time.strftime("%Y-%m-%dT%H:%M:%S", time.gmtime(record.created))
            + f".{int(record.msecs):03d}Z",
            "level": record.levelname.lower(),
            "msg": record.getMessage(),
            "component": self.component,
            "logger": record.name,
        }
        out.update(_CONTEXT.get())
        for k, v in record.__dict__.items():
            if k not in _RESERVED and not k.startswith("_"):
                out[k] = v
        if record.exc_info:
            out["error"] = self.formatException(record.exc_info)
        return json.dumps(out, default=str, separators=(",", ":"))


def setup_logging(component: str, level: str = "info") -> logging.Logger:
    root = logging.getLogger()
    for h in list(root.handlers):
        root.removeHandler(h)
    handler = logging.StreamHandler(sys.stdout)
    handler.setFormatter(JsonFormatter(component))
    root.addHandler(handler)
    root.setLevel(level.upper())
    # Chatty third-party loggers stay at warning.
    for noisy in ("botocore", "boto3", "urllib3", "faster_whisper", "uvicorn.access", "httpx"):
        logging.getLogger(noisy).setLevel(logging.WARNING)
    return logging.getLogger(component)


@contextlib.contextmanager
def log_context(**fields: Any) -> Iterator[None]:
    """Bind fields (trace_id, feed_id, transmission_id, ...) to every log line in this block."""
    merged = {**_CONTEXT.get(), **{k: v for k, v in fields.items() if v is not None}}
    token = _CONTEXT.set(merged)
    try:
        yield
    finally:
        _CONTEXT.reset(token)


def current_context() -> dict[str, Any]:
    return dict(_CONTEXT.get())

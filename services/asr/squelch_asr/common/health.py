"""Ops listener: /healthz (liveness), /readyz (dependencies), /metrics (Prometheus).

Uses FastAPI + uvicorn when installed; falls back to the stdlib HTTP server so the worker never
fails to start because of the ops endpoint.
"""

from __future__ import annotations

import json
import logging
import threading
from collections.abc import Callable
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from . import metrics
from .config import split_addr

log = logging.getLogger("squelch.health")

Check = Callable[[], bool]


class Health:
    """Holds liveness and named readiness checks.

    Checks run on a background thread every `interval_s` (each bounded by `timeout_s`) and the HTTP
    handlers serve the cached result, so a hung dependency can never block /healthz or exhaust the
    ops listener's threads.
    """

    def __init__(self, interval_s: float = 5.0, timeout_s: float = 3.0) -> None:
        self._checks: dict[str, Check] = {}
        self._alive = True
        self._interval = interval_s
        self._timeout = timeout_s
        self._cache: tuple[bool, dict[str, bool]] | None = None
        self._lock = threading.Lock()
        self._thread: threading.Thread | None = None

    def add_check(self, name: str, fn: Check) -> None:
        self._checks[name] = fn

    def set_alive(self, alive: bool) -> None:
        self._alive = alive

    def live(self) -> bool:
        return self._alive

    def evaluate(self) -> tuple[bool, dict[str, bool]]:
        """Run every check now, each bounded by the timeout (a hung check counts as failed)."""
        results: dict[str, bool] = {}
        for name, fn in list(self._checks.items()):
            box: list[bool] = [False]

            def run(fn: Check = fn, box: list[bool] = box) -> None:
                try:
                    box[0] = bool(fn())
                except Exception:
                    box[0] = False

            t = threading.Thread(target=run, name=f"check-{name}", daemon=True)
            t.start()
            t.join(self._timeout)
            results[name] = box[0] and not t.is_alive()
        out = (all(results.values()), results)
        with self._lock:
            self._cache = out
        return out

    def start(self) -> None:
        """Start the background evaluator (idempotent)."""
        if self._thread is not None:
            return

        def loop() -> None:
            import time

            while True:
                self.evaluate()
                time.sleep(self._interval)

        self._thread = threading.Thread(target=loop, name="health-checks", daemon=True)
        self._thread.start()

    def ready(self) -> tuple[bool, dict[str, bool]]:
        with self._lock:
            cached = self._cache
        if cached is not None:
            return cached
        return False, {}  # checks not registered or not evaluated yet (still starting): not ready


def _fastapi_app(health: Health):  # pragma: no cover - needs fastapi
    from fastapi import FastAPI, Response

    app = FastAPI(docs_url=None, redoc_url=None, openapi_url=None)

    @app.get("/healthz")
    def healthz() -> Response:
        ok = health.live()
        return Response(json.dumps({"ok": ok}), status_code=200 if ok else 503, media_type="application/json")

    @app.get("/readyz")
    def readyz() -> Response:
        ok, checks = health.ready()
        return Response(json.dumps({"ok": ok, "checks": checks}), status_code=200 if ok else 503,
                        media_type="application/json")

    @app.get("/metrics")
    def prom() -> Response:
        body, ctype = metrics.exposition()
        return Response(body, media_type=ctype)

    return app


def _stdlib_handler(health: Health) -> type[BaseHTTPRequestHandler]:
    class H(BaseHTTPRequestHandler):
        def log_message(self, *a: object) -> None:  # silence access log
            pass

        def _send(self, code: int, body: bytes, ctype: str) -> None:
            self.send_response(code)
            self.send_header("Content-Type", ctype)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def do_GET(self) -> None:  # noqa: N802
            if self.path == "/healthz":
                ok = health.live()
                self._send(200 if ok else 503, json.dumps({"ok": ok}).encode(), "application/json")
            elif self.path == "/readyz":
                ok, checks = health.ready()
                self._send(200 if ok else 503, json.dumps({"ok": ok, "checks": checks}).encode(), "application/json")
            elif self.path == "/metrics":
                body, ctype = metrics.exposition()
                self._send(200, body, ctype)
            else:
                self._send(404, b"not found", "text/plain")

    return H


def serve(health: Health, addr: str) -> threading.Thread:
    """Start the ops listener in a daemon thread and return it."""
    host, port = split_addr(addr)
    try:
        import uvicorn

        app = _fastapi_app(health)
        server = uvicorn.Server(uvicorn.Config(app, host=host, port=port, log_level="warning", access_log=False))
        t = threading.Thread(target=server.run, name="ops-http", daemon=True)
    except Exception:
        httpd = ThreadingHTTPServer((host, port), _stdlib_handler(health))
        t = threading.Thread(target=httpd.serve_forever, name="ops-http", daemon=True)
    t.start()
    log.info("ops listener started", extra={"addr": f"{host}:{port}"})
    return t

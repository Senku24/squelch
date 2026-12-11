"""Postgres connection pool (psycopg 3), imported lazily."""

from __future__ import annotations

import contextlib
import logging
from collections.abc import Iterator
from typing import Any

log = logging.getLogger("squelch.db")


class Database:
    def __init__(self, url: str, *, min_size: int = 1, max_size: int = 8, application_name: str = "squelch-asr"):
        from psycopg_pool import ConnectionPool  # lazy

        self._pool = ConnectionPool(
            url,
            min_size=min_size,
            max_size=max_size,
            kwargs={"application_name": application_name, "autocommit": False},
            open=True,
            timeout=10,
        )

    @contextlib.contextmanager
    def tx(self) -> Iterator[Any]:
        """A connection inside one transaction (commit on success, rollback on error)."""
        with self._pool.connection() as conn, conn.transaction():
            yield conn

    def fetchall(self, sql: str, params: Any = None) -> list[tuple[Any, ...]]:
        with self._pool.connection() as conn, conn.cursor() as cur:
            cur.execute(sql, params)
            rows = cur.fetchall() if cur.description else []
            conn.commit()
            return rows

    def fetchone(self, sql: str, params: Any = None) -> tuple[Any, ...] | None:
        rows = self.fetchall(sql, params)
        return rows[0] if rows else None

    def execute(self, sql: str, params: Any = None) -> int:
        with self._pool.connection() as conn, conn.cursor() as cur:
            cur.execute(sql, params)
            n = cur.rowcount
            conn.commit()
            return n

    def healthy(self) -> bool:
        try:
            return self.fetchone("SELECT 1") == (1,)
        except Exception:
            return False

    def close(self) -> None:
        self._pool.close()

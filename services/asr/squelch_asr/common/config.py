"""12-factor configuration helpers: typed env readers that fail loudly on bad values."""

from __future__ import annotations

import os
import re
from collections.abc import Mapping
from dataclasses import dataclass, field
from pathlib import Path


class ConfigError(ValueError):
    """Raised when an environment variable is missing or malformed."""


_DURATION = re.compile(r"^(\d+(?:\.\d+)?)(ms|s|m|h)?$")
_UNITS = {"ms": 0.001, "s": 1.0, "m": 60.0, "h": 3600.0, None: 1.0}


class Env:
    """Typed reader over a mapping (os.environ by default) so tests can pass a dict."""

    def __init__(self, source: Mapping[str, str] | None = None):
        self._src = os.environ if source is None else source

    def raw(self, key: str) -> str | None:
        v = self._src.get(key)
        if v is None:
            return None
        v = v.strip()
        return v if v != "" else None

    def str(self, key: str, default: str | None = None, *, required: bool = False) -> str:
        v = self.raw(key)
        if v is None:
            if required:
                raise ConfigError(f"{key} is required")
            return "" if default is None else default
        return v

    def int(self, key: str, default: int, *, min_value: int | None = None) -> int:
        v = self.raw(key)
        if v is None:
            return default
        try:
            out = int(v)
        except ValueError as e:
            raise ConfigError(f"{key}={v!r} is not an integer") from e
        if min_value is not None and out < min_value:
            raise ConfigError(f"{key}={out} must be >= {min_value}")
        return out

    def float(self, key: str, default: float, *, min_value: float | None = None,
              max_value: float | None = None) -> float:
        v = self.raw(key)
        if v is None:
            return default
        try:
            out = float(v)
        except ValueError as e:
            raise ConfigError(f"{key}={v!r} is not a number") from e
        if min_value is not None and out < min_value:
            raise ConfigError(f"{key}={out} must be >= {min_value}")
        if max_value is not None and out > max_value:
            raise ConfigError(f"{key}={out} must be <= {max_value}")
        return out

    def bool(self, key: str, default: bool) -> bool:
        v = self.raw(key)
        if v is None:
            return default
        lv = v.lower()
        if lv in ("1", "true", "yes", "on"):
            return True
        if lv in ("0", "false", "no", "off"):
            return False
        raise ConfigError(f"{key}={v!r} is not a boolean")

    def duration(self, key: str, default: float) -> float:
        """Seconds from values like '500ms', '10s', '8h' or a bare number of seconds."""
        v = self.raw(key)
        if v is None:
            return default
        m = _DURATION.match(v.lower())
        if not m:
            raise ConfigError(f"{key}={v!r} is not a duration (e.g. 500ms, 10s, 8h)")
        return float(m.group(1)) * _UNITS[m.group(2)]

    def list(self, key: str, default: list[str] | None = None) -> list[str]:
        v = self.raw(key)
        if v is None:
            return list(default or [])
        return [p.strip() for p in v.split(",") if p.strip()]


def repo_root() -> Path | None:
    """The monorepo root (directory holding data/telephony.csv), searched upward from this file."""
    here = Path(__file__).resolve()
    for parent in here.parents:
        if (parent / "data" / "telephony.csv").is_file():
            return parent
    return None


def default_data_path(name: str) -> str:
    env = os.environ.get("SQUELCH_DATA_DIR")
    if env:
        return str(Path(env) / name)
    root = repo_root()
    if root is not None:
        return str(root / "data" / name)
    return str(Path("/app/data") / name)


@dataclass(frozen=True)
class CommonConfig:
    """Settings every Python worker shares."""

    database_url: str
    kafka_brokers: str
    s3_endpoint: str
    s3_bucket: str
    s3_access_key: str
    s3_secret_key: str
    s3_region: str
    ops_addr: str
    log_level: str
    instance_id: str
    extra: dict[str, str] = field(default_factory=dict)

    @staticmethod
    def from_env(env: Env, *, ops_addr_key: str, ops_addr_default: str) -> CommonConfig:
        return CommonConfig(
            database_url=env.str("DATABASE_URL", required=True),
            kafka_brokers=env.str("KAFKA_BROKERS", required=True),
            s3_endpoint=env.str("S3_ENDPOINT", ""),
            s3_bucket=env.str("S3_BUCKET", "squelch-dev"),
            s3_access_key=env.str("S3_ACCESS_KEY", ""),
            s3_secret_key=env.str("S3_SECRET_KEY", ""),
            s3_region=env.str("S3_REGION", "us-east-1"),
            ops_addr=env.str(ops_addr_key, ops_addr_default),
            log_level=env.str("LOG_LEVEL", "info"),
            instance_id=env.str("INSTANCE_ID", os.environ.get("HOSTNAME", "local")),
        )


def split_addr(addr: str) -> tuple[str, int]:
    """':9115' -> ('0.0.0.0', 9115); '127.0.0.1:9115' -> ('127.0.0.1', 9115)."""
    host, _, port = addr.rpartition(":")
    if not port.isdigit():
        raise ConfigError(f"bad listen address {addr!r}")
    return (host or "0.0.0.0", int(port))

"""Worker settings, read once from the environment (see .env.example next to this file)."""

from __future__ import annotations

import os
from dataclasses import dataclass, field
from datetime import timedelta


def _env(name: str, default: str = "") -> str:
    return os.environ.get(name, default).strip()


def _float(name: str, default: float) -> float:
    v = _env(name)
    return float(v) if v else default


def _int(name: str, default: int) -> int:
    v = _env(name)
    return int(v) if v else default


def _bool(name: str, default: bool) -> bool:
    v = _env(name).lower()
    if not v:
        return default
    return v in {"1", "true", "yes", "on"}


DEFAULT_LLM_MODEL = "claude-haiku-5-5"


@dataclass(frozen=True, slots=True)
class LLMSettings:
    provider: str = "anthropic"  # anthropic | none
    api_key: str = field(default="", repr=False)
    model: str = DEFAULT_LLM_MODEL
    base_url: str = "https://api.anthropic.com"
    timeout_s: float = 20.0
    max_retries: int = 2
    max_tokens: int = 2048
    effort: str = "low"
    structured_output: bool = True

    @property
    def enabled(self) -> bool:
        return self.provider != "none" and bool(self.api_key)


@dataclass(frozen=True, slots=True)
class Settings:
    database_url: str = ""
    kafka_brokers: str = "localhost:19092"
    detector_group: str = "events-detector"
    classifier_group: str = "events-classifier"
    metrics_addr: str = ":9116"
    log_level: str = "INFO"
    llm: LLMSettings = field(default_factory=LLMSettings)
    # How long the classifier waits after detection so the transcript window includes the
    # replies that follow (e.g. "roger mayday"). The window itself is ±3 min (§3.2), capped at now.
    classify_delay: timedelta = timedelta(seconds=20)
    window_before: timedelta = timedelta(minutes=3)
    window_after: timedelta = timedelta(minutes=3)
    incident_window: timedelta = timedelta(minutes=15)
    replay_pad: timedelta = timedelta(seconds=30)
    replay_max: timedelta = timedelta(minutes=10)
    min_confidence: float = 0.6
    banter_min_humour: float = 0.8
    banter_cooldown: timedelta = timedelta(minutes=10)
    # Sweeper: candidates still unclassified after this long are classified from the database
    # (recovers from a lost `events.candidate` message or a crash between stages).
    sweep_every: timedelta = timedelta(seconds=60)
    sweep_after: timedelta = timedelta(minutes=2)
    max_classify_attempts: int = 3
    nearest_airport_km: float = 60.0

    @classmethod
    def from_env(cls) -> Settings:
        model = _env("EVENTS_LLM_MODEL") or _env("LLM_MODEL") or DEFAULT_LLM_MODEL
        provider = (_env("LLM_PROVIDER") or "anthropic").lower()
        if provider == "anthropic" and not model.startswith("claude"):
            # The shared root .env once named another vendor's model; never send it to Anthropic.
            model = DEFAULT_LLM_MODEL
        llm = LLMSettings(
            provider=provider,
            api_key=_env("LLM_API_KEY"),
            model=model,
            base_url=(_env("LLM_BASE_URL") or "https://api.anthropic.com").rstrip("/"),
            timeout_s=_float("LLM_TIMEOUT_S", 20.0),
            max_retries=_int("LLM_MAX_RETRIES", 2),
            max_tokens=_int("LLM_MAX_TOKENS", 2048),
            effort=_env("LLM_EFFORT") or "low",
            structured_output=_bool("LLM_STRUCTURED_OUTPUT", True),
        )
        return cls(
            database_url=_env("DATABASE_URL"),
            kafka_brokers=_env("KAFKA_BROKERS") or "localhost:19092",
            detector_group=_env("EVENTS_DETECTOR_GROUP") or "events-detector",
            classifier_group=_env("EVENTS_CLASSIFIER_GROUP") or "events-classifier",
            metrics_addr=_env("EVENTS_METRICS_ADDR") or ":9116",
            log_level=_env("EVENTS_LOG_LEVEL") or "INFO",
            llm=llm,
            classify_delay=timedelta(seconds=_float("EVENTS_CLASSIFY_DELAY_S", 20)),
            window_before=timedelta(seconds=_float("EVENTS_WINDOW_BEFORE_S", 180)),
            window_after=timedelta(seconds=_float("EVENTS_WINDOW_AFTER_S", 180)),
            incident_window=timedelta(seconds=_float("EVENTS_INCIDENT_WINDOW_S", 900)),
            replay_pad=timedelta(seconds=_float("EVENTS_REPLAY_PAD_S", 30)),
            replay_max=timedelta(seconds=_float("EVENTS_REPLAY_MAX_S", 600)),
            min_confidence=_float("EVENTS_MIN_CONFIDENCE", 0.6),
            banter_min_humour=_float("EVENTS_BANTER_MIN_HUMOUR", 0.8),
            banter_cooldown=timedelta(seconds=_float("EVENTS_BANTER_COOLDOWN_S", 600)),
            sweep_every=timedelta(seconds=_float("EVENTS_SWEEP_EVERY_S", 60)),
            sweep_after=timedelta(seconds=_float("EVENTS_SWEEP_AFTER_S", 120)),
            max_classify_attempts=_int("EVENTS_MAX_CLASSIFY_ATTEMPTS", 3),
            nearest_airport_km=_float("EVENTS_NEAREST_AIRPORT_KM", 60),
        )

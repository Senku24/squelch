"""Provider-agnostic LLM completion client, with the Anthropic Messages API implementation.

The classifier needs one thing from a provider: "given a system prompt, a user prompt and a JSON
schema, return the model's text". `LLMClient` is that interface; `AnthropicClient` speaks the
Messages API over HTTPS with timeouts, bounded retries (429/5xx/529/network, honouring
`retry-after`) and JSON-only output via structured outputs (`output_config.format`). Another
provider is one more class with the same `complete()`.
"""

from __future__ import annotations

import logging
import random
import time
from dataclasses import dataclass
from typing import Any, Protocol

from .config import LLMSettings

log = logging.getLogger(__name__)

ANTHROPIC_VERSION = "2026-10-21"
RETRY_STATUS = frozenset({408, 409, 429, 500, 502, 503, 504, 529})


class LLMError(Exception):
    """The call produced no usable text. `result` labels llm_calls_total."""

    def __init__(self, msg: str, result: str = "error") -> None:
        super().__init__(msg)
        self.result = result


@dataclass(frozen=True, slots=True)
class Completion:
    text: str
    model: str
    stop_reason: str | None
    input_tokens: int | None = None
    output_tokens: int | None = None


class LLMClient(Protocol):
    model: str

    def complete(self, system: str, user: str, schema: dict[str, Any] | None = None) -> Completion: ...


class AnthropicClient:
    """Claude via `POST /v1/messages`."""

    def __init__(self, cfg: LLMSettings, http: Any | None = None, sleep: Any = time.sleep) -> None:
        import httpx

        self.cfg = cfg
        self.model = cfg.model
        self._structured = cfg.structured_output
        self._sleep = sleep
        self._http = http or httpx.Client(
            base_url=cfg.base_url,
            timeout=httpx.Timeout(cfg.timeout_s, connect=5.0),
        )

    def close(self) -> None:
        self._http.close()

    def _body(self, system: str, user: str, schema: dict[str, Any] | None) -> dict[str, Any]:
        output_config: dict[str, Any] = {"effort": self.cfg.effort}
        if schema is not None and self._structured:
            output_config["format"] = {"type": "json_schema", "schema": schema}
        # No temperature/top_p/top_k: API version 2026-10-21 rejects them on every model.
        return {
            "model": self.model,
            "max_tokens": self.cfg.max_tokens,
            "system": system,
            "messages": [{"role": "user", "content": user}],
            "output_config": output_config,
        }

    def complete(self, system: str, user: str, schema: dict[str, Any] | None = None) -> Completion:
        import httpx

        headers = {
            "x-api-key": self.cfg.api_key,
            "anthropic-version": ANTHROPIC_VERSION,
            "content-type": "application/json",
        }
        attempt = 0
        while True:
            body = self._body(system, user, schema)
            try:
                resp = self._http.post("/v1/messages", json=body, headers=headers)
            except httpx.TimeoutException as e:
                if attempt < self.cfg.max_retries:
                    attempt += 1
                    self._backoff(attempt, None)
                    continue
                raise LLMError(f"timeout: {e}", "timeout") from e
            except httpx.HTTPError as e:
                if attempt < self.cfg.max_retries:
                    attempt += 1
                    self._backoff(attempt, None)
                    continue
                raise LLMError(f"transport: {e}", "error") from e

            if resp.status_code == 200:
                return self._parse(resp.json())
            if resp.status_code == 400 and "format" in body["output_config"]:
                # A model or deployment without structured outputs: fall back to prompt-only JSON
                # (the parser tolerates fences and prose) and remember it for later calls.
                log.warning("structured output rejected; retrying without output_config.format")
                self._structured = False
                continue
            if resp.status_code in RETRY_STATUS and attempt < self.cfg.max_retries:
                attempt += 1
                self._backoff(attempt, resp.headers.get("retry-after"))
                continue
            label = "rate_limited" if resp.status_code == 429 else "error"
            raise LLMError(f"http {resp.status_code}: {resp.text[:300]}", label)

    def _backoff(self, attempt: int, retry_after: str | None) -> None:
        delay = 0.5 * (2 ** (attempt - 1)) + random.uniform(0, 0.25)
        if retry_after:
            try:
                delay = max(delay, min(float(retry_after), 30.0))
            except ValueError:
                pass
        self._sleep(delay)

    def _parse(self, data: dict[str, Any]) -> Completion:
        stop = data.get("stop_reason")
        if stop == "refusal":
            raise LLMError("model declined the request", "refusal")
        text = "".join(
            b.get("text", "") for b in data.get("content") or [] if isinstance(b, dict) and b.get("type") == "text"
        )
        if not text.strip():
            raise LLMError(f"no text in response (stop_reason={stop})", "empty")
        usage = data.get("usage") or {}
        return Completion(
            text=text,
            model=str(data.get("model") or self.model),
            stop_reason=stop,
            input_tokens=usage.get("input_tokens"),
            output_tokens=usage.get("output_tokens"),
        )


def build_client(cfg: LLMSettings) -> LLMClient | None:
    """The configured client, or None for rules-only mode (no key: local dev works offline)."""
    if not cfg.enabled:
        return None
    if cfg.provider == "anthropic":
        return AnthropicClient(cfg)
    raise ValueError(f"unknown LLM_PROVIDER {cfg.provider!r} (supported: anthropic, none)")

from squelch_asr.events.config import DEFAULT_LLM_MODEL, Settings


def test_defaults(monkeypatch):
    for k in ("LLM_API_KEY", "LLM_MODEL", "EVENTS_LLM_MODEL", "LLM_PROVIDER"):
        monkeypatch.delenv(k, raising=False)
    s = Settings.from_env()
    assert s.llm.model == DEFAULT_LLM_MODEL == "claude-haiku-5-5"
    assert not s.llm.enabled
    assert s.window_before.total_seconds() == 180 and s.incident_window.total_seconds() == 900


def test_non_claude_model_ignored_for_anthropic(monkeypatch):
    monkeypatch.setenv("LLM_MODEL", "gpt-4o-mini")
    monkeypatch.setenv("LLM_API_KEY", "k")
    s = Settings.from_env()
    assert s.llm.model == "claude-haiku-5-5" and s.llm.enabled
    monkeypatch.setenv("EVENTS_LLM_MODEL", "claude-sonnet-5-5")
    assert Settings.from_env().llm.model == "claude-sonnet-5-5"

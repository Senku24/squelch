"""Shared fixtures: no models, network, Kafka or Postgres needed."""

from __future__ import annotations

import sys
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from squelch_asr.normalize import CallsignExtractor, load_telephony  # noqa: E402

SCENARIOS = ROOT / "tools" / "simulator" / "scenarios"


@pytest.fixture(scope="session")
def telephony():
    return load_telephony(str(ROOT / "data" / "telephony.csv"))


@pytest.fixture(scope="session")
def extractor(telephony):
    return CallsignExtractor(telephony)


def load_scenarios() -> list[dict]:
    yaml = pytest.importorskip("yaml")
    out = []
    for p in sorted(SCENARIOS.glob("*.yaml")):
        sc = yaml.safe_load(p.read_text())
        sc["_name"] = p.stem
        out.append(sc)
    return out


@pytest.fixture(scope="session")
def scenarios():
    return load_scenarios()

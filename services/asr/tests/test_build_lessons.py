from __future__ import annotations

import importlib.util
import json
import sys
from pathlib import Path

import pytest

pytest.importorskip("yaml")

ROOT = Path(__file__).resolve().parents[3]
_spec = importlib.util.spec_from_file_location("build_lessons", ROOT / "services/asr/scripts/build_lessons.py")
bl = importlib.util.module_from_spec(_spec)
assert _spec.loader is not None
sys.modules["build_lessons"] = bl
_spec.loader.exec_module(bl)


def test_repo_lessons_are_valid_and_cover_every_edition() -> None:
    lessons = bl.load_lessons(ROOT / "content" / "lessons")
    eds = {les.edition for les in lessons}
    assert eds == {"US", "CA", "UK", "IN"}
    for ed in eds:
        assert sum(les.edition == ed for les in lessons) >= 3


def write(tmp: Path, name: str, body: str) -> None:
    (tmp / f"{name}.yaml").write_text(body)


GOOD = """id: {id}
edition: US
track: t
ordinal: {ord}
title: T
free: true
airport: KSFO
lines:
  - {{ speaker: United 1, role: pilot, voice: pilot_us_male_1, text: "Tower, United 1, ready." }}
  - quiz: {{ prompt: "Q?", choices: ["a", "b"], answer_index: 1 }}
  - {{ speaker: SFO Tower, role: atc, voice: atc_us_female_1, text: "United 1, runway 28 left, cleared for takeoff." }}
"""


@pytest.mark.parametrize("mutate,msg", [
    (lambda s: s.replace("edition: US", "edition: FR"), "edition"),
    (lambda s: s.replace("answer_index: 1", "answer_index: 5"), "answer_index"),
    (lambda s: s.replace("voice: pilot_us_male_1", "voice: pilot_uk_male_1"), "edition"),
    (lambda s: s.replace("role: pilot, voice: pilot_us_male_1", "role: atc, voice: pilot_us_male_1"), "role"),
    (lambda s: s.replace("airport: KSFO", "airport: sfo"), "airport"),
])
def test_validation_errors(tmp_path, mutate, msg) -> None:
    write(tmp_path, "l1", mutate(GOOD.format(id="l1", ord=1)))
    with pytest.raises(bl.LessonError, match=msg):
        bl.load_lessons(tmp_path)


def test_duplicate_ordinal_and_id_mismatch(tmp_path) -> None:
    write(tmp_path, "a", GOOD.format(id="a", ord=1))
    write(tmp_path, "b", GOOD.format(id="b", ord=1))
    with pytest.raises(bl.LessonError, match="ordinal"):
        bl.load_lessons(tmp_path)
    (tmp_path / "b.yaml").unlink()
    write(tmp_path, "c", GOOD.format(id="zzz", ord=2))
    with pytest.raises(bl.LessonError, match="file name"):
        bl.load_lessons(tmp_path)


def test_build_is_idempotent(tmp_path, monkeypatch) -> None:
    src = tmp_path / "src"
    src.mkdir()
    write(src, "l1", GOOD.format(id="l1", ord=1))
    monkeypatch.setattr(bl.shutil, "which", lambda name: None)  # no ffmpeg: wav output, no radio filter
    out = tmp_path / "out"
    logs: list[str] = []
    m1 = bl.build(bl.load_lessons(src), out, bl.ToneEngine(), log=logs.append)
    first = (out / "manifest.json").read_text()
    m2 = bl.build(bl.load_lessons(src), out, bl.ToneEngine(), log=logs.append)
    assert (out / "manifest.json").read_text() == first
    assert "2 lines rendered" in logs[0] and "0 lines rendered, 2 reused" in logs[1]
    lines = [ln for ln in m1["lessons"][0]["lines"] if "audio" in ln]
    assert len(lines) == 2 and all(ln["duration_ms"] > 300 for ln in lines)
    assert all((out / ln["audio"]).exists() and ln["audio"].endswith(".wav") for ln in lines)
    assert m1["content_hash"] == m2["content_hash"]
    assert m1["lessons"][0]["lines"][1]["quiz"]["answer_index"] == 1
    assert "ON CONFLICT (id) DO UPDATE" in (out / "lessons.sql").read_text()
    assert json.loads((out / "l1.json").read_text())["id"] == "l1"
    # editing a line re-renders only that line
    write(src, "l1", GOOD.format(id="l1", ord=1).replace("ready.", "ready for departure."))
    bl.build(bl.load_lessons(src), out, bl.ToneEngine(), log=logs.append)
    assert "1 lines rendered, 1 reused" in logs[2]


def test_voice_profiles_and_tts_text() -> None:
    assert bl.resolve_voice("say", "atc_uk_female_1") in bl.PROFILES["UK"]["say"]["female"]
    assert bl.resolve_voice("say", "atc_us_male_1") != bl.resolve_voice("say", "pilot_us_male_1")
    assert bl.tts_text("United 2209, contact 120.5") == "United two two zero niner, contact one two zero decimal five"

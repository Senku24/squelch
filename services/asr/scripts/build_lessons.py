#!/usr/bin/env python3
"""Learn ATC lesson builder (WP12): validate content/lessons/*.yaml, render each line with TTS in the
edition's phraseology/accent voice profile, write audio + manifest, optionally upload to S3.

    python3 services/asr/scripts/build_lessons.py                  # make lessons
    python3 services/asr/scripts/build_lessons.py --validate-only
    python3 services/asr/scripts/build_lessons.py --engine tone --out build/lessons --upload

Engines (--engine auto picks the first available): piper (PIPER_MODEL_DIR with .onnx voices), say
(macOS), espeak-ng, tone (dependency-free placeholder beeps with speech-like timing; always works).
Idempotent: every audio file is named by the SHA-256 of (engine, resolved voice, text, radio filter,
builder version), so unchanged lines are never re-rendered or re-uploaded. Lines get a light
"radio" band-pass (300-3400 Hz) when ffmpeg is available; output is AAC .m4a (iOS/Android native)
or .wav without ffmpeg.

Outputs (default build/lessons/): <edition>/<lesson_id>/<NN>-<hash12>.<ext>, <lesson_id>.json per
lesson, manifest.json (all lessons, durations in ms) and lessons.sql (idempotent upsert for the
`lesson` table, content includes audio paths).

Markets: lessons exist for US, CA, UK and IN editions. They are synthetic teaching audio, never
recordings of real UK/Indian ATC (no audio feeds exist for those markets).
"""

from __future__ import annotations

import argparse
import hashlib
import json
import math
import os
import re
import shutil
import struct
import subprocess
import sys
import tempfile
import wave
from dataclasses import dataclass, field
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

BUILDER_VERSION = "1"
EDITIONS = ("US", "CA", "UK", "IN")
SAMPLE_RATE = 22050
ROOT = Path(__file__).resolve().parents[3]

# Voice profiles: <role>_<edition>_<gender>_<n> -> engine voice per market accent.
# say: macOS voices (en_US, en_GB, en_IN); espeak-ng: language+variant; piper: model file stems.
PROFILES: dict[str, dict[str, dict[str, list[str]]]] = {
    "US": {"say": {"female": ["Samantha", "Allison", "Ava"], "male": ["Alex", "Fred", "Tom"]},
           "espeak-ng": {"female": ["en-us+f3", "en-us+f4"], "male": ["en-us+m3", "en-us+m1"]},
           "piper": {"female": ["en_US-amy-medium", "en_US-lessac-medium"], "male": ["en_US-ryan-medium",
                                                                                      "en_US-joe-medium"]}},
    "CA": {"say": {"female": ["Samantha", "Allison"], "male": ["Alex", "Tom"]},
           "espeak-ng": {"female": ["en-us+f2"], "male": ["en-us+m2"]},
           "piper": {"female": ["en_US-amy-medium"], "male": ["en_US-ryan-medium"]}},
    "UK": {"say": {"female": ["Serena", "Kate", "Moira"], "male": ["Daniel", "Oliver"]},
           "espeak-ng": {"female": ["en-gb+f3", "en-gb-x-rp+f2"], "male": ["en-gb+m3", "en-gb-x-rp+m1"]},
           "piper": {"female": ["en_GB-jenny_dioco-medium", "en_GB-alba-medium"], "male": ["en_GB-alan-medium",
                                                                                           "en_GB-northern_english_male-medium"]}},
    "IN": {"say": {"female": ["Veena", "Isha"], "male": ["Rishi"]},
           "espeak-ng": {"female": ["en-gb+f4"], "male": ["en-gb+m4"]},
           "piper": {"female": ["en_GB-jenny_dioco-medium"], "male": ["en_GB-alan-medium"]}},
}
VOICE_RE = re.compile(r"^(atc|pilot)_(us|ca|uk|in)_(male|female)_(\d+)$")


class LessonError(ValueError):
    pass


# ------------------------------------------------------------------ validation

@dataclass
class Line:
    index: int
    speaker: str | None = None
    role: str | None = None
    voice: str | None = None
    text: str | None = None
    quiz: dict[str, Any] | None = None


@dataclass
class Lesson:
    path: Path
    id: str
    edition: str
    track: str
    ordinal: int
    title: str
    free: bool
    airport: str
    lines: list[Line] = field(default_factory=list)


def load_yaml(path: Path) -> Any:
    try:
        import yaml
    except ImportError as e:  # pragma: no cover
        venv_py = Path(__file__).resolve().parents[1] / ".venv" / "bin" / "python"
        if venv_py.exists() and Path(sys.executable).resolve() != venv_py.resolve():
            os.execv(str(venv_py), [str(venv_py), *sys.argv])  # `make lessons` with system python3
        raise SystemExit("PyYAML is required: pip install pyyaml (or create services/asr/.venv)") from e
    return yaml.safe_load(path.read_text(encoding="utf-8"))


def parse_lesson(path: Path, doc: Any) -> Lesson:
    if not isinstance(doc, dict):
        raise LessonError(f"{path.name}: not a mapping")
    for key in ("id", "edition", "track", "ordinal", "title", "airport", "lines"):
        if key not in doc:
            raise LessonError(f"{path.name}: missing {key}")
    if doc["id"] != path.stem:
        raise LessonError(f"{path.name}: id {doc['id']!r} must match the file name")
    if doc["edition"] not in EDITIONS:
        raise LessonError(f"{path.name}: edition must be one of {EDITIONS}")
    if not isinstance(doc["ordinal"], int) or doc["ordinal"] < 1:
        raise LessonError(f"{path.name}: ordinal must be a positive integer")
    if not re.fullmatch(r"[A-Z0-9]{3,4}", str(doc["airport"])):
        raise LessonError(f"{path.name}: airport must be an ICAO code")
    if not isinstance(doc["lines"], list) or not doc["lines"]:
        raise LessonError(f"{path.name}: lines must be a non-empty list")
    lesson = Lesson(path, doc["id"], doc["edition"], str(doc["track"]), doc["ordinal"], str(doc["title"]),
                    bool(doc.get("free", False)), str(doc["airport"]))
    for i, raw in enumerate(doc["lines"]):
        where = f"{path.name} line {i}"
        if not isinstance(raw, dict):
            raise LessonError(f"{where}: not a mapping")
        if "quiz" in raw:
            q = raw["quiz"]
            if not isinstance(q, dict) or not q.get("prompt") or not isinstance(q.get("choices"), list) \
                    or len(q["choices"]) < 2:
                raise LessonError(f"{where}: quiz needs prompt and at least two choices")
            ai = q.get("answer_index")
            if not isinstance(ai, int) or not 0 <= ai < len(q["choices"]):
                raise LessonError(f"{where}: answer_index out of range")
            lesson.lines.append(Line(i, quiz=q))
            continue
        for key in ("speaker", "role", "voice", "text"):
            if not raw.get(key):
                raise LessonError(f"{where}: missing {key}")
        if raw["role"] not in ("atc", "pilot"):
            raise LessonError(f"{where}: role must be atc or pilot")
        m = VOICE_RE.match(str(raw["voice"]))
        if not m:
            raise LessonError(f"{where}: voice {raw['voice']!r} must look like atc_us_female_1")
        if m.group(1) != raw["role"]:
            raise LessonError(f"{where}: voice role does not match line role")
        if m.group(2).upper() != lesson.edition:
            raise LessonError(f"{where}: voice edition must match the lesson edition ({lesson.edition})")
        lesson.lines.append(Line(i, str(raw["speaker"]), raw["role"], raw["voice"], str(raw["text"]).strip()))
    if not any(ln.text for ln in lesson.lines):
        raise LessonError(f"{path.name}: needs at least one spoken line")
    return lesson


def load_lessons(directory: Path) -> list[Lesson]:
    lessons = [parse_lesson(p, load_yaml(p)) for p in sorted(directory.glob("*.yaml"))]
    ids: set[str] = set()
    slots: set[tuple[str, str, int]] = set()
    for les in lessons:
        if les.id in ids:
            raise LessonError(f"duplicate lesson id {les.id}")
        ids.add(les.id)
        slot = (les.edition, les.track, les.ordinal)
        if slot in slots:
            raise LessonError(f"{les.id}: ordinal {les.ordinal} already used in {les.edition}/{les.track}")
        slots.add(slot)
    return lessons


# ------------------------------------------------------------------ TTS engines

def resolve_voice(engine: str, voice: str) -> str:
    m = VOICE_RE.match(voice)
    assert m, voice
    edition, gender, n = m.group(2).upper(), m.group(3), int(m.group(4))
    choices = PROFILES[edition].get(engine, {}).get(gender) or [""]
    # ATC and pilots with the same number get different voices so roles stay distinguishable.
    offset = 0 if m.group(1) == "atc" else 1
    return choices[(n - 1 + offset) % len(choices)]


def tts_text(text: str) -> str:
    """Speak like radio: digits one by one (2209 -> 'two two zero niner'), 'niner', runway sides."""
    names = {"0": "zero", "1": "one", "2": "two", "3": "three", "4": "four", "5": "five", "6": "six",
             "7": "seven", "8": "eight", "9": "niner"}

    def digits(m: re.Match[str]) -> str:
        s = m.group(0)
        if "." in s:
            a, b = s.split(".", 1)
            return " ".join(names[c] for c in a) + " decimal " + " ".join(names[c] for c in b.rstrip("0") or "0")
        return " ".join(names[c] for c in s)

    out = re.sub(r"\b\d+(\.\d+)?\b", digits, text)
    return out


class Engine:
    name = "base"

    def available(self) -> bool:
        raise NotImplementedError

    def render(self, text: str, voice: str, out_wav: Path) -> None:
        raise NotImplementedError


class ToneEngine(Engine):
    """Placeholder: one soft tone per syllable-ish chunk, so timing and balloons can be tested."""

    name = "tone"

    def available(self) -> bool:
        return True

    def render(self, text: str, voice: str, out_wav: Path) -> None:
        seed = int(hashlib.sha256((voice + text).encode()).hexdigest()[:8], 16)
        f0 = 220.0 + (seed % 7) * 15 if voice.startswith("atc") else 150.0 + (seed % 5) * 12
        frames = bytearray()

        def silence(ms: int) -> None:
            frames.extend(b"\x00\x00" * int(SAMPLE_RATE * ms / 1000))

        silence(80)
        for word in text.split():
            n = int(SAMPLE_RATE * min(0.45, 0.12 + 0.045 * len(word)))
            for i in range(n):
                env = math.sin(math.pi * i / n)
                v = env * 0.25 * math.sin(2 * math.pi * f0 * i / SAMPLE_RATE)
                frames.extend(struct.pack("<h", int(v * 32767)))
            silence(70 if not word.endswith((",", ".")) else 220)
        silence(80)
        with wave.open(str(out_wav), "wb") as w:
            w.setnchannels(1)
            w.setsampwidth(2)
            w.setframerate(SAMPLE_RATE)
            w.writeframes(bytes(frames))


class SayEngine(Engine):
    name = "say"

    def available(self) -> bool:
        return sys.platform == "darwin" and shutil.which("say") is not None

    def render(self, text: str, voice: str, out_wav: Path) -> None:
        base = ["say", "-r", "190", "-o", str(out_wav), "--file-format=WAVE", f"--data-format=LEI16@{SAMPLE_RATE}"]
        if voice and subprocess.run([*base[:1], "-v", voice, *base[1:], tts_text(text)],
                                    capture_output=True).returncode == 0:
            return
        r = subprocess.run([*base, tts_text(text)], capture_output=True)  # voice not installed: system voice
        if r.returncode != 0:
            raise RuntimeError(f"say failed: {r.stderr.decode(errors='replace')}")


class EspeakEngine(Engine):
    name = "espeak-ng"

    def available(self) -> bool:
        return shutil.which("espeak-ng") is not None

    def render(self, text: str, voice: str, out_wav: Path) -> None:
        r = subprocess.run(["espeak-ng", "-v", voice or "en-us", "-s", "170", "-w", str(out_wav), tts_text(text)],
                           capture_output=True)
        if r.returncode != 0:
            raise RuntimeError(f"espeak-ng failed: {r.stderr.decode(errors='replace')}")


class PiperEngine(Engine):
    name = "piper"

    def __init__(self) -> None:
        self.model_dir = Path(os.environ.get("PIPER_MODEL_DIR", "")) if os.environ.get("PIPER_MODEL_DIR") else None

    def available(self) -> bool:
        return shutil.which("piper") is not None and self.model_dir is not None and self.model_dir.is_dir() \
            and any(self.model_dir.glob("*.onnx"))

    def render(self, text: str, voice: str, out_wav: Path) -> None:
        assert self.model_dir is not None
        model = self.model_dir / f"{voice}.onnx"
        if not model.exists():
            model = sorted(self.model_dir.glob("*.onnx"))[0]
        r = subprocess.run(["piper", "--model", str(model), "--output_file", str(out_wav)],
                           input=tts_text(text).encode(), capture_output=True)
        if r.returncode != 0:
            raise RuntimeError(f"piper failed: {r.stderr.decode(errors='replace')[:300]}")


ENGINES: dict[str, type[Engine]] = {"piper": PiperEngine, "say": SayEngine, "espeak-ng": EspeakEngine,
                                    "tone": ToneEngine}


def pick_engine(name: str) -> Engine:
    if name != "auto":
        eng = ENGINES[name]()
        if not eng.available():
            raise SystemExit(f"TTS engine {name!r} is not available on this machine")
        return eng
    for key in ("piper", "say", "espeak-ng", "tone"):
        eng = ENGINES[key]()
        if eng.available():
            return eng
    return ToneEngine()  # pragma: no cover


# ------------------------------------------------------------------ build

def wav_duration_ms(path: Path) -> int:
    with wave.open(str(path), "rb") as w:
        return int(round(w.getnframes() * 1000 / w.getframerate()))


def encode(src_wav: Path, dst: Path, radio: bool) -> None:
    filters = "highpass=f=300,lowpass=f=3400,acompressor=threshold=-18dB:ratio=3" if radio else "anull"
    r = subprocess.run(["ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-i", str(src_wav),
                        "-af", filters, "-ac", "1", "-ar", "22050", "-c:a", "aac", "-b:a", "48k", str(dst)],
                       capture_output=True)
    if r.returncode != 0:
        raise RuntimeError(f"ffmpeg failed: {r.stderr.decode(errors='replace')[:300]}")


def line_hash(engine: str, resolved_voice: str, text: str, radio: bool, ext: str) -> str:
    key = json.dumps([BUILDER_VERSION, engine, resolved_voice, text, radio, ext], ensure_ascii=False)
    return hashlib.sha256(key.encode()).hexdigest()


def sha256_file(path: Path) -> str:
    return hashlib.sha256(path.read_bytes()).hexdigest()


def build(lessons: list[Lesson], out: Path, engine: Engine, *, radio: bool = True, force: bool = False,
          log: Any = print) -> dict[str, Any]:
    out.mkdir(parents=True, exist_ok=True)
    use_ffmpeg = shutil.which("ffmpeg") is not None
    ext = "m4a" if use_ffmpeg else "wav"
    radio = radio and use_ffmpeg
    durations_path = out / ".durations.json"
    try:
        durations: dict[str, int] = json.loads(durations_path.read_text())
    except (OSError, ValueError):
        durations = {}
    rendered = reused = 0
    manifest_lessons = []
    for les in lessons:
        lines_out: list[dict[str, Any]] = []
        for ln in les.lines:
            if ln.quiz is not None:
                lines_out.append({"index": ln.index, "quiz": ln.quiz})
                continue
            assert ln.text and ln.voice
            voice = resolve_voice(engine.name, ln.voice)
            h = line_hash(engine.name, voice, ln.text, radio, ext)
            rel = Path(les.edition) / les.id / f"{ln.index:02d}-{h[:12]}.{ext}"
            dst = out / rel
            if force or not dst.exists() or h not in durations:
                dst.parent.mkdir(parents=True, exist_ok=True)
                with tempfile.TemporaryDirectory() as td:
                    tmp = Path(td) / "line.wav"
                    engine.render(ln.text, voice, tmp)
                    durations[h] = wav_duration_ms(tmp)
                    if use_ffmpeg:
                        encode(tmp, dst, radio)
                    else:
                        shutil.copyfile(tmp, dst)
                rendered += 1
            else:
                reused += 1
            lines_out.append({"index": ln.index, "speaker": ln.speaker, "role": ln.role, "voice": ln.voice,
                              "text": ln.text, "audio": rel.as_posix(), "duration_ms": durations[h],
                              "sha256": sha256_file(dst)})
        entry = {"id": les.id, "edition": les.edition, "track": les.track, "ordinal": les.ordinal,
                 "title": les.title, "free": les.free, "airport": les.airport, "lines": lines_out}
        entry["content_hash"] = hashlib.sha256(json.dumps(entry, sort_keys=True).encode()).hexdigest()
        (out / f"{les.id}.json").write_text(json.dumps(entry, indent=2, ensure_ascii=False) + "\n")
        manifest_lessons.append(entry)
    durations_path.write_text(json.dumps(durations, indent=0, sort_keys=True))
    manifest = {"schema_version": 1, "engine": engine.name, "format": ext, "radio_filter": radio,
                "lessons": manifest_lessons}
    digest = hashlib.sha256(json.dumps(manifest, sort_keys=True).encode()).hexdigest()
    manifest_path = out / "manifest.json"
    generated_at = datetime.now(UTC).strftime("%Y-%m-%dT%H:%M:%SZ")
    try:
        old = json.loads(manifest_path.read_text())
        if old.get("content_hash") == digest:
            generated_at = old.get("generated_at", generated_at)  # unchanged content: keep the file identical
    except (OSError, ValueError):
        pass
    manifest = {**manifest, "content_hash": digest, "generated_at": generated_at}
    manifest_path.write_text(json.dumps(manifest, indent=2, ensure_ascii=False) + "\n")
    (out / "lessons.sql").write_text(lessons_sql(manifest_lessons))
    log(f"lessons: {len(lessons)} lessons, {rendered} lines rendered, {reused} reused ({engine.name}, {ext}) -> {out}")
    return manifest


def _sql_str(s: str) -> str:
    return "'" + s.replace("'", "''") + "'"


def lessons_sql(entries: list[dict[str, Any]]) -> str:
    rows = []
    for e in entries:
        content = {"airport": e["airport"], "lines": [{k: v for k, v in ln.items() if k != "index"}
                                                       for ln in e["lines"]]}
        rows.append(f"  ({_sql_str(e['id'])}, {_sql_str(e['edition'])}, {_sql_str(e['track'])}, {e['ordinal']}, "
                    f"{_sql_str(e['title'])}, {'true' if e['free'] else 'false'}, "
                    f"{_sql_str(json.dumps(content, ensure_ascii=False))}::jsonb)")
    return ("-- Generated by services/asr/scripts/build_lessons.py. Idempotent.\n"
            "INSERT INTO lesson (id, edition, track, ordinal, title, free, content) VALUES\n"
            + ",\n".join(rows)
            + "\nON CONFLICT (id) DO UPDATE SET edition = EXCLUDED.edition, track = EXCLUDED.track, "
              "ordinal = EXCLUDED.ordinal, title = EXCLUDED.title, free = EXCLUDED.free, content = EXCLUDED.content;\n")


def upload(out: Path, manifest: dict[str, Any], prefix: str = "lessons") -> int:  # pragma: no cover - needs S3
    import boto3

    client = boto3.client("s3", endpoint_url=os.environ.get("S3_ENDPOINT") or None,
                          aws_access_key_id=os.environ.get("S3_ACCESS_KEY") or None,
                          aws_secret_access_key=os.environ.get("S3_SECRET_KEY") or None,
                          region_name=os.environ.get("S3_REGION", "us-east-1"))
    bucket = os.environ.get("S3_BUCKET")
    if not bucket:
        raise SystemExit("S3_BUCKET is required for --upload")
    sent = 0
    for les in manifest["lessons"]:
        for ln in les["lines"]:
            if "audio" not in ln:
                continue
            key = f"{prefix}/{ln['audio']}"
            try:
                client.head_object(Bucket=bucket, Key=key)
                continue  # content-addressed: already there
            except Exception:
                pass
            ctype = "audio/mp4" if key.endswith(".m4a") else "audio/wav"
            client.upload_file(str(out / ln["audio"]), bucket, key,
                               ExtraArgs={"ContentType": ctype, "CacheControl": "public, max-age=31536000, immutable"})
            sent += 1
    client.upload_file(str(out / "manifest.json"), bucket, f"{prefix}/manifest.json",
                       ExtraArgs={"ContentType": "application/json", "CacheControl": "no-cache"})
    return sent


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description="Build Learn ATC lesson audio and manifest")
    ap.add_argument("--lessons-dir", default=os.environ.get("LESSONS_DIR", str(ROOT / "content" / "lessons")))
    ap.add_argument("--out", default=os.environ.get("LESSONS_OUT", str(ROOT / "build" / "lessons")))
    ap.add_argument("--engine", default=os.environ.get("LESSONS_TTS", "auto"), choices=["auto", *ENGINES])
    ap.add_argument("--no-radio", action="store_true", help="skip the radio band-pass filter")
    ap.add_argument("--force", action="store_true", help="re-render every line")
    ap.add_argument("--validate-only", action="store_true")
    ap.add_argument("--upload", action="store_true", help="upload audio + manifest to S3 (S3_* env)")
    a = ap.parse_args(argv)
    try:
        lessons = load_lessons(Path(a.lessons_dir))
    except LessonError as e:
        print(f"lesson validation failed: {e}", file=sys.stderr)
        return 1
    if a.validate_only:
        print(f"{len(lessons)} lessons valid")
        return 0
    manifest = build(lessons, Path(a.out), pick_engine(a.engine), radio=not a.no_radio, force=a.force)
    if a.upload:
        print(f"uploaded {upload(Path(a.out), manifest)} new audio files")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

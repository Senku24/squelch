"""Turn a corrected labelling CSV into a training manifest with a leak-free train/eval split.

    python -m squelch_asr.finetune.prepare labels.csv --out data/ft-2026-12 [--eval-fraction 0.1] [--no-download]
"""

from __future__ import annotations

import argparse
import csv
import hashlib
import json
import sys
from collections.abc import Callable
from dataclasses import dataclass
from pathlib import Path

ROLES = {"atc", "pilot", "unknown"}


@dataclass(frozen=True)
class Example:
    transmission_id: str
    feed_id: str
    day: str
    audio_uri: str
    audio_url: str
    text: str
    speaker_role: str
    callsigns: tuple[str, ...]
    duration_s: float


def read_corrected(path: str) -> tuple[list[Example], int]:
    """Returns examples and the number of skipped rows (#skip or empty text)."""
    out: list[Example] = []
    skipped = 0
    with open(path, newline="", encoding="utf-8") as fh:
        for row in csv.DictReader(fh):
            corrected = (row.get("corrected_text") or "").strip()
            if corrected == "#skip":
                skipped += 1
                continue
            text = corrected or (row.get("transcript") or "").strip()
            if not text:
                skipped += 1
                continue
            role = (row.get("corrected_speaker_role") or row.get("speaker_role") or "unknown").strip().lower()
            if role not in ROLES:
                role = "unknown"
            calls = (row.get("corrected_callsigns") or row.get("callsigns") or "").split()
            out.append(Example(row["transmission_id"], row["feed_id"], row["start_ts"][:10], row["audio_uri"],
                               row.get("audio_url") or "", text, role, tuple(c.upper() for c in calls),
                               float(row.get("duration_s") or 0)))
    return out, skipped


def split(examples: list[Example], eval_fraction: float = 0.1) -> tuple[list[Example], list[Example]]:
    """Hold out whole (feed, day) buckets so eval audio never shares a session with training audio."""
    train, ev = [], []
    for ex in examples:
        h = int(hashlib.sha256(f"{ex.feed_id}:{ex.day}".encode()).hexdigest()[:8], 16) / 0xFFFFFFFF
        (ev if h < eval_fraction else train).append(ex)
    return train, ev


def write_manifest(examples: list[Example], out: Path, name: str,
                   fetch: Callable[[Example], bytes] | None = None) -> Path:
    clips = out / "clips"
    clips.mkdir(parents=True, exist_ok=True)
    path = out / f"{name}.jsonl"
    with path.open("w", encoding="utf-8") as fh:
        for ex in examples:
            audio = clips / f"{ex.transmission_id}.ogg"
            if fetch is not None and not audio.exists():
                audio.write_bytes(fetch(ex))
            fh.write(json.dumps({"audio": str(audio), "text": ex.text, "duration_s": ex.duration_s,
                                 "feed_id": ex.feed_id, "speaker_role": ex.speaker_role,
                                 "callsigns": list(ex.callsigns)}) + "\n")
    return path


def main(argv: list[str] | None = None) -> int:  # pragma: no cover - CLI
    ap = argparse.ArgumentParser(prog="python -m squelch_asr.finetune.prepare")
    ap.add_argument("csv")
    ap.add_argument("--out", required=True)
    ap.add_argument("--eval-fraction", type=float, default=0.1)
    ap.add_argument("--no-download", action="store_true")
    a = ap.parse_args(argv if argv is not None else sys.argv[1:])
    examples, skipped = read_corrected(a.csv)
    train, ev = split(examples, a.eval_fraction)
    fetch = None
    if not a.no_download:
        import os

        from ..common.s3 import S3Store

        store = S3Store(os.environ.get("S3_ENDPOINT", ""), os.environ.get("S3_BUCKET", ""),
                        os.environ.get("S3_ACCESS_KEY", ""), os.environ.get("S3_SECRET_KEY", ""))
        fetch = lambda ex: store.get(ex.audio_uri)  # noqa: E731
    out = Path(a.out)
    write_manifest(train, out, "train", fetch)
    write_manifest(ev, out, "eval", fetch)
    print(json.dumps({"train": len(train), "eval": len(ev), "skipped": skipped, "out": str(out)}))
    return 0


if __name__ == "__main__":  # pragma: no cover
    raise SystemExit(main())

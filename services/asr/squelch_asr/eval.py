"""Accuracy metrics for the WP8 gates: word error rate (< 10%) and callsign recall (> 95%).

Both reference and hypothesis go through the same aviation normaliser, so "two eight left" and
"28L" score as the same word. CLI: `python -m squelch_asr.eval refs.jsonl hyps.jsonl`, where each
line is {"id": ..., "text": ..., "callsign": optional ground truth}.
"""

from __future__ import annotations

import json
import sys
from dataclasses import dataclass

from .normalize import CallsignExtractor, normalize_text
from .normalize.callsigns import distinct


def words(text: str) -> list[str]:
    return [t.text.lower() for t in normalize_text(text)]


def edit_distance(ref: list[str], hyp: list[str]) -> int:
    prev = list(range(len(hyp) + 1))
    for i, r in enumerate(ref, 1):
        cur = [i]
        for j, h in enumerate(hyp, 1):
            cur.append(min(prev[j] + 1, cur[j - 1] + 1, prev[j - 1] + (r != h)))
        prev = cur
    return prev[-1]


def wer(refs: list[str], hyps: list[str]) -> float:
    errors = total = 0
    for r, h in zip(refs, hyps, strict=True):
        rw, hw = words(r), words(h)
        errors += edit_distance(rw, hw)
        total += len(rw)
    return errors / total if total else 0.0


@dataclass
class RecallReport:
    expected: int
    found: int

    @property
    def recall(self) -> float:
        return self.found / self.expected if self.expected else 1.0


def callsign_recall(pairs: list[tuple[str, str]], extractor: CallsignExtractor) -> RecallReport:
    """pairs: (hypothesis text, ground-truth callsign) for transmissions that speak the callsign."""
    found = 0
    for text, truth in pairs:
        calls, _ = extractor.extract(normalize_text(text))
        if truth in distinct(calls):
            found += 1
    return RecallReport(len(pairs), found)


def main(argv: list[str] | None = None) -> int:  # pragma: no cover - CLI
    from .normalize import load_telephony

    argv = argv if argv is not None else sys.argv[1:]
    if len(argv) != 2:
        print("usage: python -m squelch_asr.eval refs.jsonl hyps.jsonl", file=sys.stderr)
        return 2
    from pathlib import Path

    refs = {d["id"]: d for d in map(json.loads, Path(argv[0]).read_text().splitlines()) if d}
    hyps = {d["id"]: d for d in map(json.loads, Path(argv[1]).read_text().splitlines()) if d}
    ids = [i for i in refs if i in hyps]
    w = wer([refs[i]["text"] for i in ids], [hyps[i]["text"] for i in ids])
    ex = CallsignExtractor(load_telephony())
    pairs = [(hyps[i]["text"], refs[i]["callsign"]) for i in ids if refs[i].get("callsign")
             and refs[i]["callsign"] in distinct(ex.extract(normalize_text(refs[i]["text"]))[0])]
    rep = callsign_recall(pairs, ex)
    print(json.dumps({"n": len(ids), "wer": round(w, 4), "callsign_recall": round(rep.recall, 4),
                      "callsigns_expected": rep.expected}))
    return 0 if w < 0.10 and rep.recall > 0.95 else 1


if __name__ == "__main__":  # pragma: no cover
    raise SystemExit(main())

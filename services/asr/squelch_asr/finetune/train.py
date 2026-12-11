"""Fine-tuning skeleton (not run by the worker; needs transformers, datasets, torch, ctranslate2).

    python -m squelch_asr.finetune.train data/ft-2026-12 --base openai/whisper-small.en --out models/ft

Steps (TODO when a labelled set exists):
1. Load train.jsonl / eval.jsonl, decode clips to 16 kHz (squelch_asr.audio.decode).
2. Seq2SeqTrainer on WhisperForConditionalGeneration; light SpecAugment and radio-noise augmentation;
   freeze the encoder for the first epoch; lr 1e-5; early stop on eval WER (squelch_asr.eval.wer).
3. Convert: `ct2-transformers-converter --model <out>/best --output_dir <out>/ct2 --quantization int8_float16`.
4. Publish the CTranslate2 directory to the model volume and set ASR_MODEL_FINAL / ASR_FINAL_VERSION.
"""

from __future__ import annotations

import argparse
import sys


def main(argv: list[str] | None = None) -> int:  # pragma: no cover - skeleton
    ap = argparse.ArgumentParser(prog="python -m squelch_asr.finetune.train")
    ap.add_argument("data")
    ap.add_argument("--base", default="openai/whisper-small.en")
    ap.add_argument("--out", required=True)
    ap.add_argument("--epochs", type=int, default=3)
    a = ap.parse_args(argv if argv is not None else sys.argv[1:])
    try:
        import transformers  # noqa: F401
    except ImportError:
        print("fine-tuning needs: pip install transformers datasets torch ctranslate2", file=sys.stderr)
        return 2
    raise NotImplementedError(f"training stub: implement Seq2SeqTrainer for {a.base} on {a.data} -> {a.out}")


if __name__ == "__main__":  # pragma: no cover
    raise SystemExit(main())

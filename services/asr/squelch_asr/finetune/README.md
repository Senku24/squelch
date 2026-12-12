# Fine-tuning pipeline (stub)

Goal: adapt Whisper to airband audio (noise, clipped words, ATC phraseology) using **our own
receivers' audio** plus human-corrected transcripts. Never train on LiveATC, Broadcastify or any
third-party recordings. Raw audio is deleted after 30 days (docs/OPEN_QUESTIONS.md #8), so the
loop runs inside that window.

```
label_export.py ──CSV──▶ labellers fill corrected_* columns ──▶ prepare.py ──▶ manifest.jsonl + clips/
                                                                     │
                                       train.py (HF transformers Seq2Seq) ◀┘
                                                                     │
                       ct2-transformers-converter ──▶ CTranslate2 model ──▶ ASR_MODEL_FINAL / _STREAMING
```

1. Export: `python -m squelch_asr.label_export --feed <id> --from <iso> --to <iso> --out labels.csv --presign 604800`
2. Correct: fill `corrected_text` (verbatim, numbers as spoken digits are fine; the normaliser handles
   both), `corrected_speaker_role` (atc | pilot | unknown), `corrected_callsigns` (space-separated ICAO,
   e.g. `UAL2209`), `notes`. Leave `corrected_text` empty to keep the model's transcript; write `#skip`
   to drop the clip (unintelligible, stuck mic, non-English).
3. Prepare: `python -m squelch_asr.finetune.prepare labels.csv --out data/ft-2026-12` downloads clips,
   writes `manifest.jsonl` (`audio`, `text`, `duration_s`, `feed_id`, `speaker_role`) and a held-out
   split by feed and day (no leakage between train and eval).
4. Train: `python -m squelch_asr.finetune.train data/ft-2026-12 --base openai/whisper-small.en --out models/ft`
   (skeleton: needs `transformers`, `datasets`, `torch`, `ctranslate2`; not in the worker image).
5. Gate: `python -m squelch_asr.eval refs.jsonl hyps.jsonl` must show WER < 10% and callsign recall > 95%
   on the held-out set **and** on the simulator TTS scenarios before a new `ASR_FINAL_VERSION` ships.
   Bump `ASR_FINAL_VERSION` (and `ASR_FINAL_RANK` when the new model should win) so transcripts stay
   immutable per `(transmission_id, model_version)`.

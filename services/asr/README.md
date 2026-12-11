# services/asr: ASR, parsing and attribution (WP8)

Python 3.14 workers that turn closed transmissions into captions and, when sure, a highlighted aircraft.
Audio never waits on this service: the relay reads from ingest directly, and captions may degrade
or arrive late (`delayed: true`), but nothing here blocks playback.

```
transmissions.closed ──► Runner (newest-first queue, manual commits, DLQ)
                          │
                          ├─ streaming pass (small model, beam 1)  ─► transcripts.partial (cumulative)
                          │     └─ rank-0 transcript row + attr-…/stream attribution
                          └─ final pass (large model, beam 5, ATC prompt)
                                ├─ normalise → callsigns → speaker role → attribution
                                ├─ rank-1 transcript row (INSERT … ON CONFLICT DO NOTHING)
                                ├─ transcripts  (speaker_label, delayed?)
                                └─ attributions (attr-…/final; the API reads the newest)
```

## Layout

| Path | What |
| --- | --- |
| `squelch_asr/common/` | Shared helpers reused by the WP10 events worker: env config, JSON logs, metrics, Kafka (OffsetTracker, DLQ), Postgres pool, S3, health server, feature flags, topic validation |
| `squelch_asr/normalize/` | Aviation normaliser (numbers, niner/tree/fife, FL350, 28L, 120.500, N123AB, C-FABC), telephony table, callsign extractor |
| `squelch_asr/role.py`, `voice.py` | Speaker role (text 0.45 / position 0.30 / voice 0.25); per-feed, per-shift controller voice cache |
| `squelch_asr/attribution/` | Scorer per BUSINESS_LOGIC §1, geometry, fuzzy matching, Postgres candidate repo |
| `squelch_asr/engines/` | `faster-whisper` engine and a deterministic `fake` engine |
| `squelch_asr/pipeline.py`, `worker.py`, `scheduler.py` | Processor, runner, newest-first queue |
| `squelch_asr/label_export.py`, `eval.py`, `finetune/` | Labelling export CLI, WER/callsign-recall eval, fine-tune data prep (training is a stub) |
| `scripts/build_lessons.py` | WP12 Learn ATC TTS build (`make lessons`) |

## Safety rules enforced here

- **Never a wrong highlight.** Attribution abstains below `attr_min` (0.75) or when the margin to the
  runner-up is below `attr_margin` (0.20). It also abstains when a confusable callsign is nearby
  (same prefix with a digit permutation, Levenshtein ≤ 1, or Jaro-Winkler ≥ 0.90), and refuses
  inheritance when partial-callsign fragments disagree. The `ambiguous_callsigns` simulator scenario
  must produce zero highlights (tested).
- **Blocked aircraft** (LADD / owner-blocked) are excluded in the candidate SQL, checked again in the
  pipeline, and nulled by a DB trigger (migration 0004). Label export strips their callsigns.
- **Voiceprints** (MFCC statistics) stay in memory only, per feed and shift, and are never stored.
- No third-party audio or ADS-B sources are used.

## Metrics (`:9115/metrics`)

`transcript_latency_seconds{stage=partial|final}`, `attribution_score`, `attribution_null_total{reason}`,
`consumer_lag_messages{group,topic}`, `asr_engine_seconds{model}`, `asr_jobs_total{result}`,
`asr_errors_total{kind}`, `asr_queue_depth`, `asr_delayed_total`, `asr_stream_skipped_total`,
`asr_speaker_role_total{role}`, `asr_callsigns_total`, `asr_produce_errors_total{topic}`.

Logs are JSON lines with `trace_id`, `feed_id`, `transmission_id`, `component`, `latency_ms`.
`/healthz` is liveness; `/readyz` checks Postgres, Kafka and the loaded final model.

## Run

```sh
python3.14 -m venv services/asr/.venv
services/asr/.venv/bin/pip install -e "services/asr[dev]"
cp services/asr/.env.example services/asr/.env   # edit as needed
services/asr/.venv/bin/python -m squelch_asr      # needs Postgres, Redpanda, MinIO (make dev)
```

In Docker Compose the `asr` service runs on CPU (int8) with `tiny.en` / `small.en`, caching weights in the
`asrmodels` volume. Set `ASR_ENGINE=fake` to skip model downloads, or `ASR_DEVICE=cuda` on a GPU host.
The same image can host the events worker with a command override.

## Test

```sh
cd services/asr
.venv/bin/pytest -q          # unit + simulator-scenario replay (no models, Kafka or DB)
.venv/bin/ruff check .
```

## Tools

```sh
# Labelling export (CSV of transcripts + audio URIs)
.venv/bin/squelch-label-export --feed <uuid> --from 2026-12-01 --to 2026-12-02 --out labels.csv --presign 3600

# WER / callsign recall against a reference JSONL
.venv/bin/python -m squelch_asr.eval ref.jsonl hyp.jsonl

# Learn ATC lessons: validate, synthesise, write manifest + lessons.sql (optionally upload)
.venv/bin/python scripts/build_lessons.py --validate-only
.venv/bin/python scripts/build_lessons.py --engine tone --out ../../build/lessons
```

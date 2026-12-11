# Event worker (WP10)

`python -m squelch_asr.events` turns transcripts and fused positions into incident events:
rules produce **candidates**, a classifier confirms or rejects them and writes the card text, high
severity waits for a reviewer, and low/medium publish through the outbox to `events.confirmed`.
Spec: `docs/BUSINESS_LOGIC.md` §3, `docs/BACKEND.md` §6–7, `contracts/events.md`.

```
transcripts ─┐                        ┌─> events.candidate ─> classifier ─┬─ rejected
attributions ├─> detector (rules) ─> event row (candidate)                 ├─ high/hijack: stays candidate,
positions.fused┘     merge / dedupe                                        │   review_requested_at set
                                                                           └─ low/medium: confirmed ─> published
                                                                                + outbox events.confirmed (same tx)
```

## Modules

| File | Role |
| --- | --- |
| `rules.py` | Phrase rules on normalised transcript text, squawk 7500/7600/7700 transitions, go-around vertical profile, runway-conflict check, positions summary |
| `dedupe.py` | `dedupe_key = type:icao24-or-feed:120s-bucket`, incident family, merge-target choice |
| `classifier.py` | `EventClassifier` interface, `LLMClassifier` (±3 min window + positions summary, JSON-only, validated), `RulesClassifier` fallback |
| `llm.py` | `LLMClient` interface, `AnthropicClient` (Messages API over HTTPS, timeouts, retries, structured outputs) |
| `store.py` | `EventStore` interface, `PostgresEventStore` (conditional transitions, outbox in the same transaction) |
| `pipeline.py` | `Detector` and `Classifier` stages, independent of Kafka |
| `worker.py` | Kafka consumers (detector / classifier threads), sweeper, DLQ, `/healthz` `/readyz` `/metrics` |
| `_infra.py` | JSON logs, Prometheus metrics, health server, Kafka wrappers (self-contained) |

## Rules (§3.1)

| Type | Trigger | Severity |
| --- | --- | --- |
| emergency | "mayday", "pan pan" (also "may day", "pan-pan"), squawk 7700 | high |
| hijack | squawk 7500 | high |
| radio_failure | squawk 7600 | medium |
| go_around | "go around"/"going around", or descending below 1,000 ft AGL then climbing > 500 ft within 60 s | medium |
| bird_strike | "bird strike", "hit/struck birds", "birds"/"flock" within ~8 words of "engine" | high |
| runway_incursion | "stop stop stop", "cancel takeoff clearance", "abort takeoff"; "hold position" only when positions show a fast mover within 2 km of another aircraft on the ground | high |
| medical | "medical emergency", "paramedics", "medevac", "passenger" only next to a medical word | medium |
| diversion | "divert(ing)", "diversion" | medium |
| tfr | "TFR", "temporary flight restriction", "airspace/airport closed" | medium |
| laser | "laser" (ASR variants "lazer", "lased") | medium |
| banter | light-chatter pre-filter, one candidate per feed per 10 min; confirmed only by LLM humour score ≥ 0.8 | low |

A signal matching several rules in the **incident family** (emergency, hijack, bird strike, medical,
radio failure, diversion) is one candidate named by the highest-priority type; e.g. "Mayday ... bird
strike" is one `emergency` whose title mentions the bird strike.

## Idempotence and dedupe

- `event.dedupe_key` is UNIQUE: `INSERT ... ON CONFLICT (dedupe_key) DO NOTHING`. Replaying the same
  transcripts gives the same transmission start times, hence the same key and the same row.
- Before inserting, an advisory-locked lookup merges the candidate into an open event about the same
  aircraft (icao24 or callsign) whose last signal is within 120 s (same type) or the 15 min incident
  window (incident family), or the same type on the same feed within 120 s. Merges link the
  transmissions (`event_transmission`, `ON CONFLICT DO NOTHING`) and grow the replay window (padded
  30 s, capped at 10 min).
- `events.candidate` is produced only when a new row is created. The classifier skips anything that is
  not an unclassified candidate, and every transition is `UPDATE ... WHERE status = 'candidate' AND
  classified_at IS NULL` (then `WHERE status = 'confirmed'` for publish), on top of the schema's
  forward-only trigger.

## Review and publish

- The schema forbids a high event in `confirmed` without `reviewed_by`, so high severity (and hijack)
  stays `candidate` with title/summary/quote filled and `review_requested_at` set: that is the review
  queue (`event_review_queue` index). The admin approve endpoint moves it candidate → confirmed →
  published in one transaction, sets `reviewed_by` and `published_at`, and inserts
  `outbox(topic='events.confirmed', key=id, payload=event_payload(id))`. Reject: candidate → rejected.
- Low/medium: confirmed, then published in the same transaction when the flag
  `events_autopublish_max_severity` (`"none" | "low" | "medium"`, seeded `"medium"` by 0008) allows;
  otherwise they wait as `confirmed` for the admin approve (confirmed → published + outbox).
- `event_payload(uuid)` (SQL, 0008) builds the OpenAPI `Event` object for the outbox, so the worker
  and the API write identical messages. The API's existing `RunOutbox` drains all topics.

`mayday_bird_strike.yaml` (C4): the Mayday call, the 7700 squawk and "roger mayday" merge into one
high `emergency` event awaiting review; replays land on the same row. "Exactly one published event"
is reached when a reviewer approves it through the admin endpoint. `go_around.yaml` (C5): one medium
`go_around` published without review (rules + vertical profile merge by callsign).

## Classifier

- Runs only for candidates (cost scales with candidates), after `EVENTS_CLASSIFY_DELAY_S` so the
  window includes replies; window = ±3 min around detection, capped at now; plus a positions summary.
- Anthropic Messages API, default model `claude-haiku-5-5` (`EVENTS_LLM_MODEL`/`LLM_MODEL`), API
  version `2026-10-21`, `output_config.format` JSON schema (falls back to prompt-only JSON if a
  deployment rejects it), effort `low`, bounded retries honouring `retry-after`.
- Output validated: title ≤ 70 and summary ≤ 140 characters, no exclamation marks, quote must be
  words actually in the window (else the rule's quote), confidence < 0.6 → rejected.
- The rule table stays authoritative for type and severity: the LLM can confirm, reject and write
  text, never lower a severity (so high always gets a human).
- On LLM failure the candidate is retried by the sweeper; after `EVENTS_MAX_CLASSIFY_ATTEMPTS` it is
  classified rules-only. Without `LLM_API_KEY` everything is rules-only (banter always rejected).
- Transcripts are untrusted radio text: the prompt treats them as data.

## Privacy

Blocked aircraft never appear on `positions.fused`; candidates whose icao24 or callsign matches
`blocked_aircraft` (icao24 or registration) are dropped as well. The event aircraft comes only from
the attributor (`attributions`, null when unsure) or an exact ADS-B squawk — never from a callsign
guess — and a late attribution fills `icao24` only if it is still empty and the event unpublished.
Titles use callsigns as broadcast; no owner identity is ever looked up.

## Metrics and logs

`events_candidates_total{type}`, `events_confirmed_total{type}`, `events_rejected_total{type}`,
`events_published_total{type}`, `llm_calls_total{result}` (ok, error, timeout, rate_limited, refusal,
empty, parse_error, skipped), `llm_latency_seconds`, `consumer_lag_messages{group,topic}`,
`events_messages_total{topic,result}`. JSON logs carry `trace_id`, `feed_id`, `transmission_id`,
`event_id`, `dedupe_key`, `component=events`.

## Dependencies (merge into services/asr/pyproject.toml)

Runtime: `psycopg[binary]>=3.2`, `psycopg-pool>=3.2`, `confluent-kafka>=2.6`, `httpx>=0.28`,
`prometheus-client>=0.21`. Tests: `pytest>=8`.

## Configuration

See `.env.example` in this directory. Health: `:9116/healthz`, `/readyz`, `/metrics`.

## Not yet covered

- FAA TFR feed ingestion (tfr from the feed, not just radio phrases) and ADS-B destination-change
  diversions: positions carry no destination today.
- Runway geometry: "hold position" conflict uses distance heuristics near the airport point.

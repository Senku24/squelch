# Backend design

A set of small services around one Postgres (with TimescaleDB), one Redpanda event log and an S3-compatible object store, in a single cloud region behind a CDN. **Live audio never waits on AI:** the relay reads straight from ingest, so captions and highlights can fail without silencing a feed.

Interfaces in detail: `contracts/`. Schema: `db/schema.sql`. Algorithms: `docs/BUSINESS_LOGIC.md`.

## 1. Key decisions

| Decision | Choice | Why not the alternative |
| --- | --- | --- |
| Store billing | RevenueCat; raw store notifications archived in `store_event` | Direct App Store Server Notifications v2 + Google RTDN is two integrations of undifferentiated work. Revisit only if fees matter at scale |
| Live delivery | LL-HLS over the CDN, 400 ms parts, 2 s segments | WebRTC needs an SFU fleet and does not cache at the CDN, poor for 100x spikes on one emergency feed. LL-HLS gives a 2–4 s budget; validate p95 < 6 s on cellular early |
| Messaging | Redpanda (Kafka API), one cluster | A plain queue lacks replay, per-feed ordering (key = feed_id), several independent consumers and lag as a metric. The one slightly exotic choice |
| Data store | Postgres 16 + TimescaleDB | Position volume is modest; one engine means one backup, one auth model and joins to transmissions |
| Topology | Single region + CDN | 99.9% feed availability is bounded by receivers, not the region; edge buffering covers cloud blips |

## 2. Components

| # | Component | Type | Responsibility |
| --- | --- | --- | --- |
| a | Edge daemon | Daemon on each receiver | Squelch, Opus encode, stream, 72 h disk ring buffer, ADS-B forward |
| b | Ingest | Stream consumer | Terminate edge streams, VAD segmentation, write Transmission + audio, publish `transmissions.closed`, feed packager |
| c | Live relay | Origin + CDN | LL-HLS `rt` and `d60` (60 s delayed) renditions, signed URLs, origin shield |
| d | ASR + attribution | GPU queue consumers | Streaming captions, final transcript, speaker role, callsign to aircraft match |
| e | ADS-B fusion | Daemon | Own receivers + adsb.lol, dedupe, smoothing, phase of flight, block list |
| f | Event detector | Consumer | Rules, then LLM classifier on candidates, human review for high severity |
| g | Push notifier | Worker | APNs + FCM, caps, quiet hours, ledger |
| h | Public API | REST + WebSocket | Sessions, feeds, streams, history, search, follow, clips, alerts, lessons, admin |
| i | Entitlements | Webhook + cron | RevenueCat webhook, reconcile, tier in token |
| j | Retention | Cron | Audio, clips, positions retention; orphan cleanup |

Data flow: edge → ingest → (object store, `transmissions.closed`, packager) → ASR → `transcripts`, `attributions` → event detector → `events.confirmed` → notifier. The WebSocket gateway fans out from `transcripts`, `attributions`, `positions.fused`, `feed.health` and `follow.changes`.

## 3. Data model summary

See `db/schema.sql` for the DDL. Key invariants:

| Entity | Invariants |
| --- | --- |
| Feed | `market` never UK or IN (CHECK); audio only when `legal_status='live'`; unique (receiver_id, frequency_khz) |
| Transmission | id = hash(feed_id, start_ts); immutable once `end_ts` set (trigger); `source` live or backfill; backfill never reaches the relay |
| Transcript | PK (transmission_id, model_version); never mutated; API serves the highest-ranked model |
| AircraftPosition | Timescale hypertable PK (icao24, ts); blocked aircraft never inserted; 30 days raw, then 1-minute downsample |
| Attribution | PK (transmission_id, model_version); icao24 nullable; highlight only above threshold and margin |
| Event | Unique `dedupe_key`; forward-only state machine candidate → confirmed → published, or → rejected; high severity requires `reviewed_by` before confirmed |
| Entitlement | Unique (store, original_transaction_id); optimistic `last_event_at` |
| Clip | Max 5 minutes; unique `share_slug` |
| UsageCounter | PK (user_id, day); atomic quota |
| PushLedger | PK (event_id, user_id) |

## 4. Failure modes

| Failure | Detect | User sees | Recovery |
| --- | --- | --- | --- |
| Receiver offline | No health or audio for 20 s | Feed "Off air" within 60 s | Edge reconnects with backoff, then backfills; page if a top-100 feed is offline > 2 min |
| Stuck squelch | Squelch duty > 80% for 60 s or transmission > 60 s | Feed "Degraded", auto-muted | Edge forces re-squelch; maintenance ticket |
| Edge network drop | Seq gap, heartbeat | Live gap | Backfill archive from ring buffer |
| ASR backlog | Consumer lag > 10 s | Captions marked delayed; audio continues | Autoscale GPUs; newest first, backlog later |
| Unsure attribution | Score below threshold or margin too small | No highlight | Threshold and margin check; sampled human review |
| adsb.lol outage | Errors, staleness | Own-receiver coverage only | Circuit breaker; resume |
| Duplicate events | Dedupe key conflict | Nothing | Upsert keeps one row |
| Push storm | Send rate per event | Nothing | Per-event rate cap, per-user daily cap, only published events |
| Store webhook late, duplicate, out of order | `store_event.event_id`, `last_event_at` | Nothing | Ignore older; daily reconcile and on app foreground |
| Legal takedown | Admin action | Feed disappears | Kill switch: stop issuing URLs, origin rejects on refresh, CDN purge; playback ends within 60 s |
| Viral spike on one feed | Listener growth rate | Nothing | CDN request collapsing, origin shield, pre-scaled WS tier; shed captions then positions before audio |
| CDN cost spike | Egress budget alert | Nothing | 24 kbps Opus; free tier uses `d60` only; per-account concurrency limit |
| Postgres failover | Health | Brief API errors (503) | Managed HA; existing streams continue because signed URLs are stateless |
| Redpanda down | Broker health | Captions pause | Audio path does not depend on it |
| Edge clock skew | `clock_offset` in hello | Nothing | Correct timestamps; warn > 500 ms |

## 5. Authorization

| Principal | Credential | May do |
| --- | --- | --- |
| Anonymous device | JWT, tier free | `d60` audio, `rt` for one home feed, map, 3 replays/day, Learn ATC first lessons |
| Signed-in user | JWT, tier from entitlement | Premium features; own clips, alerts, lesson progress |
| Edge device | mTLS certificate | Publish to its own feeds only |
| Internal service | Workload identity | Topic ACLs per service |
| Reviewer | SSO + role `reviewer` | Review queue |
| Admin | SSO + role `admin` | Kill switch, legal_status, flags; audit-logged |

Tier is checked at token mint and again when issuing each stream or history URL. `rt` and `d60` are different signed paths with rotated HMAC keys. Postgres row-level security protects user-owned tables. Block list applied server-side before storage and again on search.

## 6. Idempotence and concurrency

- All consumers are at-least-once and idempotent: hashed transmission ids, transcript upsert per model version, event `dedupe_key` (120 s window per type and aircraft or feed), push ledger, `store_event` unique id.
- Per-feed ordering via partition key `feed_id`; one ingest owner per feed via a Redis lease.
- Conditional updates for event transitions (`UPDATE ... WHERE status = expected`) and entitlements (`WHERE last_event_at < $new`).
- Replay quota: `INSERT ... ON CONFLICT (user_id, day) DO UPDATE SET replays_used = usage_counter.replays_used + 1 WHERE usage_counter.replays_used < 3 RETURNING replays_used`; no row returned means quota hit.
- Outbox table drained to Redpanda for `events.confirmed` and `entitlement.changes`.
- Audio upload first, then the row, then publish; orphan objects cleaned by cron.
- Push: ledger insert first, then send (accept a rare missed push over a duplicate).
- `Idempotency-Key` header required on `POST /v1/clips` and other non-naturally-idempotent POSTs; stored 24 h in Redis.

## 7. Observability

Logs: structured JSON with `trace_id` (one per transmission, minted at the edge, carried in Redpanda headers), `feed_id`, `transmission_id`, `user_hash`, `component`, `latency_ms`.

Metrics (Prometheus names):

| Metric | Type |
| --- | --- |
| `feed_last_packet_age_seconds{feed}` | gauge |
| `feed_squelch_duty_ratio{feed}`, `feed_snr_db{feed}` | gauge |
| `air_to_ear_seconds` | histogram (client-reported) |
| `transcript_latency_seconds` | histogram |
| `consumer_lag_messages{group,topic}` | gauge |
| `attribution_score`, `attribution_null_total` | histogram, counter |
| `event_review_decisions_total{decision}` | counter |
| `push_sent_total{result}` | counter |
| `entitlement_mismatch_total` | counter |
| `listeners_concurrent{feed}` | gauge |
| `http_requests_total`, `http_request_duration_seconds` | RED |
| `cdn_egress_bytes_total` | counter |

SLOs and alerts:

| SLO | Target | Alert |
| --- | --- | --- |
| Air-to-ear | p50 < 3 s, p95 < 6 s | Page if p95 > 6 s for 10 min |
| Transcript latency | p95 < 1.5 s after transmission end | Page if > 3 s for 5 min |
| Feed availability | 99.9% per live feed per month | Page when a top-100 feed is offline > 2 min |
| Outage visibility | In-app within 60 s | Synthetic check |
| API | 99.9% success, p95 < 300 ms | Burn-rate alerts |
| High-severity review | First look < 5 min | Page reviewer on call at 10 min |
| Entitlements | Mismatches ≈ 0 | Ticket on reconcile diff |
| Edge clock | Skew < 500 ms | Warn |

Healthchecks: `/healthz` (liveness) and `/readyz` (dependencies) per cloud service; edge pushes heartbeats and runs under a systemd watchdog.

## 8. Tech choices

Go for edge, ingest, fusion, API and notifier; Python for ASR workers. Managed Postgres 16 + TimescaleDB, S3-compatible storage, Redis for leases, rate limits and WebSocket fan-out. Self-hosted Whisper-class ASR (faster-whisper) with a small streaming model for fast captions and a larger model for correction; versioned. LLM classifier only after rules flag a candidate, so cost scales with candidates, not traffic. Opus at the edge; AAC-LC fallback rendition. APNs and FCM directly. No service mesh; one API service, not microservices.

## 9. Open questions

See `docs/OPEN_QUESTIONS.md`.

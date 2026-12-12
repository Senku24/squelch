# api

REST and WebSocket gateway for the apps ([contracts/openapi.yaml](../../contracts/openapi.yaml), [contracts/websocket.md](../../contracts/websocket.md)): sessions, feeds, signed stream grants, history, home feed, config, aircraft and flight search, the RevenueCat webhook, and live positions over `GET /v1/ws`.

| Concern | How |
| --- | --- |
| Sessions | `POST /v1/session`: device session, Sign in with Apple/Google (JWKS-verified ID token), or refresh. Access token: HS256 JWT, 15 min, claims `tier`, `product`, `home_feed_id`, `market`, `edition`; `kid` allows key rotation (`JWT_SIGNING_KEY_PREVIOUS`). Refresh tokens are opaque, stored as SHA-256, rotated on every use; reusing a spent one revokes its whole family. |
| Market | Storefront first (`GBR`→UK), then the trusted CDN country header, then US. UK/India get the edition notice and no live audio. |
| Paywall rules | Tier is **re-read from Postgres** for `/stream` and `/history`, never trusted from the token. Free: `d60` everywhere, `rt` only on the home feed (changeable once per 7 days); 3 replays per UTC day (atomic `usage_counter` upsert), last 24 h, never newer than now−60 s. Monthly/flight pass: 24 h. Annual/student: 30 days. Denials are `402` with `upgrade_context`. |
| Feeds | Only `legal_status = 'live'` feeds exist to clients: pending (Canada) is `404`, disabled is `403 feed_disabled`, offline is `503 feed_offline` + `Retry-After: 15`. |
| Streams | `GET /v1/feeds/{id}/stream` returns `RELAY_PUBLIC_URL/v1/live/{feed}/{rt\|d60}/{exp}.{sig}/master.m3u8` (+ `aac.m3u8` fallback), signed with the relay's key, valid 5 min to start. |
| History | Best transcript by `model_rank`, latest attribution; attributions to LADD/owner-blocked aircraft are returned without the aircraft. Audio is a presigned S3 GET (`AUDIO_URL_TTL`). |
| Entitlements | [internal/entitlements](internal/entitlements): RevenueCat webhook (shared-secret auth, raw event stored, out-of-order safe by `last_event_at`), `entitlement.changes` via a transactional outbox drained to Redpanda by one replica at a time, daily reconcile against the RevenueCat REST API (never revokes on absence). |
| Limits | Redis fixed window per user (or IP for public routes): `API_RATE_LIMIT_PER_MIN`, `/session` `API_SESSION_RATE_LIMIT_PER_MIN`; fails open if Redis is down. |
| Aircraft, search | `GET /v1/aircraft/{icao24}`: registry row + latest position of the last 30 min (free: newest position ≤ now−60 s). `GET /v1/search`: flights by icao24, registration, or callsign prefix heard in the last 15 min (top 20); airports/centers come in WP12. Blocked aircraft (icao24 or registration) are `404` / never listed. |
| Errors | RFC 7807 `application/problem+json` with the contract's `code`. |

## WebSocket (`GET /v1/ws`, WP7)

Connect with `?token=<access_token>` or `Authorization: Bearer`; a missing or bad token is `401` problem+json before the upgrade. Messages follow [contracts/websocket.md](../../contracts/websocket.md).

- `subscribe` `bbox` [w,s,e,n] (w<e, s<n, each side ≤ 5°) or `aircraft` (icao24) → `subscribed {sub_id, channel, delay_seconds}`, then one `positions` message per second per subscription (sent even when empty; aircraft not heard for 30 s left out). `feed` subscriptions are validated (live feeds only) and acknowledged; captions and highlights arrive in WP8.
- Delay, tier re-read from Postgres on every subscribe: premium 0; free 60 s, except a bbox centred within 30 nm of the home feed's airport (real time, like the home feed's audio). Free `aircraft` subscriptions are always 60 s.
- Limits per connection: 3 feed, 1 bbox, 1 aircraft (`too_many_subscriptions`). `ping` → `pong`; `player_report` feeds `air_to_ear_seconds`; `follow`/`unfollow` are accepted (WP11). The server closes connections idle for 60 s (clients ping every 20 s).
- Source: every replica tails `positions.fused` **without a consumer group** (all partitions, starting `WS_FREE_DELAY + 40 s` back so the delayed view is full at start) into an in-memory buffer holding one point per aircraft per second. Blocked aircraft are dropped on ingest, purged on each block list refresh (`BLOCKLIST_REFRESH_EVERY`) and filtered again at send time; the buffer accepts nothing until the first block list load.
- Slow clients: per-connection queue of 8 positions frames; when full the oldest is dropped (`ws_messages_dropped_total`), and a queue full for over 10 s closes the connection (1008). Writes time out after 5 s. A database failure during `subscribe` closes with 1013 (retry with backoff).

## Run

```sh
make dev                                   # whole stack; API on :8080
# or locally against `make dev` infra:
cd services/api && set -a && . ./.env.example && set +a && go run ./cmd/api
curl -s localhost:8080/v1/session -d '{"device_id":"dev-device-0001","storefront":"USA","platform":"ios","app_version":"1.0.0"}'
```

Listeners: `:8080` API, `127.0.0.1:9113` `/metrics` `/healthz` `/readyz` (pings Postgres and Redis). Every variable is in [.env.example](.env.example).

## Test

```sh
go test -race ./...                                    # unit tests (fake JWKS, miniredis)
API_TEST_DATABASE_URL=postgres://squelch:squelch@localhost:55432/squelch?sslmode=disable \
  go test -race ./...                                  # + Postgres: A1, A3–A6, L2, refresh rotation, webhooks, outbox, aircraft/search block list
API_TEST_KAFKA_BROKERS=localhost:19092 go test -race ./internal/positions   # + Redpanda: group-less positions tail
```

## Metrics

`http_requests_total{route,method,code}`, `http_request_duration_seconds`, `api_stream_grants_total{rendition}`, `api_replays_total{result}`, `api_rate_limited_total{class}`, `api_sessions_total{kind}`, `revenuecat_webhooks_total{type,result}`, `entitlement_mismatch_total`, `outbox_sent_total{topic}`, `outbox_publish_errors_total`, `ws_connections`, `ws_subscriptions{channel}`, `ws_messages_sent_total{type}`, `ws_messages_dropped_total{type}`, `ws_slow_client_closes_total`, `air_to_ear_seconds`, `positions_buffer_aircraft`, `positions_ingested_total{result}`, `positions_blocklist_last_refresh_timestamp_seconds`, `consumer_lag_messages{group="api-ws",topic="positions.fused"}`. Logs carry `component` (`ws`, `positions`) and `user_hash` (SHA-256 prefix, never the raw id). Traces via OTLP when `OTEL_EXPORTER_OTLP_ENDPOINT` is set.

## Replay, clips, Learn, privacy (WP9, WP12, WP15)

Endpoints: `GET /v1/positions`, `POST /v1/clips` (Idempotency-Key), `GET /v1/clips/{slug}`, `GET /v1/search` (flights, airports, centers, `best`), `GET|POST /v1/airport-requests`, `GET /v1/lessons`, `GET /v1/lessons/{id}`, `PUT /v1/lessons/{id}/progress`, `POST /v1/sessions/listening`, `GET /v1/me/logbook`, `GET|POST /v1/me/export`, `DELETE /v1/me`.

| Command | What it does |
| --- | --- |
| `go run ./cmd/clipworker` | Renders pending clips with ffmpeg (audio m4a; captioned 1080×1080 mp4 for premium). Image target `clipworker`; `/metrics` on `:9114` |
| `go run ./cmd/retention [-force] [-full]` | One retention run: audio past `AUDIO_RETENTION`, expired clips, position policy check, orphaned objects. The API also runs it daily (`RETENTION_ENABLED`) |
| `go run ./cmd/contentload [-check]` | Validates and upserts `content/lessons`, `content/stamps.yaml` and `data/telephony.csv`. The API loads them at startup when `CONTENT_DIR` is set |
| `go run ./cmd/blockaudit [-api URL -token T] [-fix]` | Fails (exit 1) if any blocked aircraft is in positions, the 1-minute downsample, attributions, events, search, Redis or a running API |

Lesson audio: `s3://$S3_BUCKET/lessons/{lesson_id}/manifest.json` = `{"lesson_id": "...", "lines": [{"index": 0, "key": "lessons/{id}/000.m4a"}]}`.

Metrics: `api_clips_requested_total{result}`, `api_clip_urls_issued_total{kind}`, `api_replay_positions_total{result}`, `api_search_total{first}`, `api_stamps_awarded_total{stamp}`, `api_privacy_requests_total{kind,result}`, `clips_rendered_total{result}`, `clip_render_seconds{output}`, `clip_bytes_uploaded_total`, `retention_deleted_total{kind}`, `retention_run_seconds`, `retention_errors_total{kind}`, `retention_last_success_timestamp_seconds{kind}`, `retention_position_policies`.

# api

REST gateway for the apps ([contracts/openapi.yaml](../../contracts/openapi.yaml)): sessions, feeds, signed stream grants, history, home feed, config and the RevenueCat webhook. The WebSocket gateway (WP7) will live here too.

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
| Errors | RFC 7807 `application/problem+json` with the contract's `code`. |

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
  go test -race ./...                                  # + Postgres: A1, A3–A6, L2, refresh rotation, webhooks, outbox
```

## Metrics

`http_requests_total{route,method,code}`, `http_request_duration_seconds`, `api_stream_grants_total{rendition}`, `api_replays_total{result}`, `api_rate_limited_total{class}`, `api_sessions_total{kind}`, `revenuecat_webhooks_total{type,result}`, `entitlement_mismatch_total`, `outbox_sent_total{topic}`, `outbox_publish_errors_total`. Traces via OTLP when `OTEL_EXPORTER_OTLP_ENDPOINT` is set.

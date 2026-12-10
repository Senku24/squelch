# ingest

Terminates receiver sessions ([contracts/edge-protocol.md](../../contracts/edge-protocol.md)) and turns them into durable, relayed audio:

| Concern | How |
| --- | --- |
| Receiver auth | mTLS (TLS 1.3, client cert required); the certificate fingerprint maps to a `receiver` row. Revoked or unknown certs get 403. `hello.receiver_id` must match. |
| Feed ownership | Redis lease `lease:ingest:feed:{id}` = `{instance, live_url}`, TTL 10 s, renewed every 3 s ([contracts/relay.md §1](../../contracts/relay.md)). A held feed closes the session with **4409**; the edge retries. One session per receiver: the newest wins after the old one has flushed. |
| Live relay | `GET /internal/v1/feeds/{id}/live` (Bearer `INTERNAL_TOKEN`) streams open/audio/close/heartbeat records to the relay. A mid-carrier join gets a synthetic open. Only live audio; never backfill. Audio never waits on storage or AI. |
| Storage | Per-feed writer: VAD split (discontinuity, ≥ 1.5 s quiet gap, 60 s cap) → Ogg Opus to `audio/{feed}/{yyyy}/{mm}/{dd}/{id}.ogg` → `transmission` row (`ON CONFLICT DO NOTHING`, id = `hex(sha256(feed_id‖start_ms))[:32]`) → `transmissions.closed`. Times are corrected by the receiver's clock offset. |
| Acks | `ack.through_seq` only for audio that is stored. A storage failure closes the session (1011) so the edge reconnects and backfills. |
| Backfill | On `backfill_offer`, ingest requests exactly the missing sub-ranges (≤ 30 min each) with an HMAC-signed `put_url` on its own edge listener (`PUT /v1/edge/upload/{id}`, mTLS, ≤ 64 MB). Uploads are verified against the request and stored with `source = 'backfill'`. |
| Health | Offline 20 s after the last packet; degraded on duty > 0.8 for 60 s, a carrier open > 60 s or a forced re-squelch in the last 60 s. Upserts `feed_status` and publishes `feed.health`. |
| ADS-B | LADD/owner-blocked ICAO addresses are dropped before anything stores them; the rest go to `positions.raw` with clock-corrected timestamps. |
| Bus | Bounded queue with a retrying producer, so a Redpanda outage never blocks audio. |

## Run

```sh
make dev                       # whole stack incl. ingest, relay and a looping simulator
# or locally against `make dev` infra:
cd services/ingest && set -a && . ./.env.example && set +a && go run ./cmd/ingest
```

Listeners: `:7443` edge (mTLS), `:8090` internal live stream, `127.0.0.1:9111` `/metrics` `/healthz` `/readyz` (pings Postgres, Redis, Redpanda, S3). Every variable is in [.env.example](.env.example). Requires libopus (cgo) for VAD.

## Test

```sh
go test -race ./...            # unit + in-process mTLS server tests (fake edge, Mem fakes)
make e2e-stack                 # C2 against real Postgres/Redis/Redpanda/MinIO with the simulator
INGEST_TEST_DATABASE_URL=postgres://squelch:squelch@localhost:55432/squelch?sslmode=disable go test ./internal/store/
```

## Metrics

`ingest_edge_sessions`, `ingest_edge_sessions_total{result}`, `ingest_edge_frames_total{type}`, `ingest_seq_gap_frames_total{feed}`, `feed_last_packet_age_seconds`, `feed_squelch_duty_ratio`, `feed_snr_db`, `feed_state{state}`, `ingest_transmissions_total{source}`, `ingest_write_failures_total`, `ingest_write_seconds`, `ingest_backfill_requests_total`, `ingest_backfill_uploads_total{result}`, `ingest_backfill_frames_total`, `ingest_receiver_clock_offset_ms`, `ingest_positions_total{result}`, `ingest_live_subscribers`, `ingest_bus_backlog_messages`, `ingest_bus_dropped_total`, `ingest_lease_conflicts_total`.

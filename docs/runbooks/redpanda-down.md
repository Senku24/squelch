# Redpanda down or consumers lagging

**Alerts:** `RedpandaDown` (page), `IngestBusBacklog`, `ConsumerLagHigh`, `OutboxPublishErrors`, `IngestWriteFailures`.

**User impact (BACKEND §4, ACCEPTANCE C6):** captions, highlights, positions on the map, event pushes and follow updates pause. **Live audio continues**, because the relay reads straight from ingest. Alertmanager mutes the lag alerts that RedpandaDown causes.

## Steps

1. Confirm `AudioStalled` is quiet. If audio also stopped, run [audio-latency.md](audio-latency.md) first.
2. Broker health: `rpk cluster health`. In managed Redpanda or MSK, check the provider console for disk, partition leadership and broker restarts.
3. Ingest buffers `transmissions.closed` in memory (`ingest_bus_backlog_messages`). If `ingest_bus_dropped_total` rises, transmissions are still in Postgres and S3. ASR backfill can re-enqueue them from the table after recovery (`SELECT id FROM transmission WHERE start_ts > now() - interval '1 hour' AND id NOT IN (SELECT transmission_id FROM transcript)`).
4. Outbox rows (`events.confirmed`, `entitlement.changes`) wait in Postgres and drain automatically. Do not re-insert them by hand.
5. After recovery, the consumers catch up. Everything is idempotent (hashed transmission ids, transcript upsert per model, event `dedupe_key`, push ledger), so replay creates no duplicates.

**Kubernetes caveat:** ingest's `/readyz` checks Kafka as well as Postgres, Redis and S3. If that endpoint is used as the Kubernetes readiness probe, a Redpanda outage takes ingest out of the Service and stops audio. Use `/healthz` for ingest readiness, or remove Kafka from its readiness set. (Reported in WP15.)

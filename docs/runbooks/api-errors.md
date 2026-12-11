# API errors, latency, Postgres or Redis

**Alerts:** `APIErrorBudgetBurnFast` (page: 14.4x burn), `APIErrorBudgetBurnSlow`, `APILatencyHigh` (p95 > 300 ms), `ServiceDown`, `WebSocketShedding`, `EntitlementMismatch`.

## Triage

1. API dashboard: which routes return 5xx? `GET /readyz` on the API ops port tells you which dependency is failing (Postgres, Redis, Kafka, S3).
2. Postgres failover: managed HA takes 30–120 s. Users see brief 503s. **Existing streams keep playing** (signed URLs are stateless), so don't restart the relay.
3. Redis down: rate limits, Idempotency-Key storage and leases are affected. Ingest leases expire after 10 s, so audio may blip until Redis returns. Restore Redis first.
4. A bad deploy: roll back (the previous image tag is in the deploy log).

## WebSocket shedding

The gateway sheds captions first, then positions, and never audio (C8). Sustained `WebSocketShedding` means the WS tier is under-provisioned: scale the API deployment, which is pre-scaled for spikes. The load test is the sizing reference: `tools/loadtest ws` (50k connections).

## Entitlement mismatch

The daily RevenueCat reconcile found a difference between our `entitlement` rows and RevenueCat. The reconcile corrects it automatically. Open a ticket if more than 10 a day; check webhook delivery (`revenuecat_webhooks_total{result}`) and the `REVENUECAT_WEBHOOK_SECRET` rotation.

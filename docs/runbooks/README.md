# Runbooks

One page per incident type. Every Prometheus alert (`infra/observability/prometheus/rules/alerts.yml`) links here through `runbook_url`. Start with [incident-comms.md](incident-comms.md) for anything users can see.

| Runbook | Alerts | Typical trigger |
| --- | --- | --- |
| [kill-switch.md](kill-switch.md) | — (manual) | Legal takedown, counsel request, receiver owner request |
| [canada-legal-flip.md](canada-legal-flip.md) | — (manual) | Counsel sign-off for Canadian audio |
| [feed-offline.md](feed-offline.md) | FeedOffline, FeedSilent, StuckSquelch, RelayUpstreamDown, EdgeClockSkew | Receiver or site problem |
| [audio-latency.md](audio-latency.md) | AirToEarLatencyHigh, AirToEarLatencyP50High, AudioStalled | Relay, CDN or network |
| [asr-backlog.md](asr-backlog.md) | ASRBacklog, ASRWorkersDown, TranscriptLatencyHigh, Highlight* | GPU capacity, model regression |
| [redpanda-down.md](redpanda-down.md) | RedpandaDown, IngestBusBacklog, ConsumerLagHigh, OutboxPublishErrors, IngestWriteFailures | Broker outage |
| [adsblol-outage.md](adsblol-outage.md) | AdsbLolBreakerOpen, AdsbLolBreakerOpenLong, FusionWriteErrors | Upstream ADS-B outage or quota |
| [ladd-import-failure.md](ladd-import-failure.md) | LADDImportFailed, LADDImportMissing, BlocklistStale, BlocklistRefreshFailing | Privacy block list |
| [push-provider-outage.md](push-provider-outage.md) | PushFailureRateHigh, NotifierDown | APNs or FCM outage, bad credentials |
| [api-errors.md](api-errors.md) | APIErrorBudgetBurn*, APILatencyHigh, ServiceDown, WebSocketShedding, EntitlementMismatch | API, Postgres, Redis |
| [data-deletion-request.md](data-deletion-request.md) | — (support) | PIPEDA, UK GDPR or DPDP request; owner block request |
| [incident-comms.md](incident-comms.md) | HighSeverityReviewSlow, CDNEgressBudget | Anything users notice |

Ground rules that hold in every incident:

- **Audio never waits on AI.** Never "fix" a caption or highlight problem by restarting ingest or relay.
- **Never show a wrong highlight.** If attribution is in doubt, turn highlights off (`PUT /v1/admin/flags/highlights_enabled {"value": false}`), don't tune thresholds live.
- **Never create a UK or Indian audio feed**, not even temporarily, not even "to test". The database refuses it; don't try to get around it.
- **Never point anything at LiveATC, Broadcastify, OpenSky, airplanes.live, adsb.fi or ADS-B Exchange** as a fallback. Their terms forbid it.

# Feed offline, silent or stuck

**Alerts:** `FeedOffline` (page: off air for more than 2 min), `FeedSilent` (no packet for 20 s), `StuckSquelch` (duty > 80%), `RelayUpstreamDown`, `EdgeClockSkew`.

**User impact:** the feed shows "Off air" (within 60 s) or "Degraded". Other feeds are unaffected. A followed flight shows the gap state, not silence.

## Triage

1. Audio path dashboard, filtered to the feed: is `feed_last_packet_age_seconds` climbing? Is `ingest_edge_sessions` down for that receiver?
2. Is it one feed or every feed on a receiver? All feeds of one receiver means a site, network or receiver box problem. Many receivers means ingest, mTLS or a cloud network problem.
3. Ingest logs: `component=ingest feed_id=<id>`. Look for lease conflicts (`ingest_lease_conflicts_total`) and mTLS failures.

## Fix

| Cause | Action |
| --- | --- |
| Receiver offline (power, ISP) | Contact the site host (receiver sheet). The edge reconnects with backoff and **backfills** the archive from its 72 h ring buffer. Live audio does not backfill |
| Ingest lease stuck | The lease expires in 10 s. If two ingest instances fight, check `ingest_lease_conflicts_total` and restart the stale instance |
| Certificate expired | Re-provision the receiver certificate (admin provisioning). Check `ingest_edge_sessions_total{result="tls"}` |
| Stuck squelch | The edge forces a re-squelch automatically and the feed is auto-muted. If it persists for more than 10 min, file a maintenance ticket (antenna or cable, local interference) |
| Clock skew > 500 ms | SSH to the box and check chrony/NTP. Timestamps are corrected server-side, but skew degrades attribution |

## After

If a top-100 feed was off air for more than 15 min, note it in the monthly availability report (99.9% per feed). C2 in `docs/ACCEPTANCE.md` is the regression test: `tools/chaos/receiver-drop.sh`.

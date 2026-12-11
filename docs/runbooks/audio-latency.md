# Audio latency high or audio stalled

**Alerts:** `AirToEarLatencyHigh` (page: p95 > 6 s for 10 min), `AirToEarLatencyP50High`, `AudioStalled` (page: the relay is connected to ingest but stopped publishing parts).

## AudioStalled: treat as an outage

1. Audio path dashboard: is `relay_parts_published_total` flat for every feed or one? Check `relay_timeline_skips_total` and `relay_dropped_frames_total`.
2. Every feed: relay process problem. Check CPU throttling and the AAC encoder (`relay_aac_encoder_restarts_total`, ffmpeg). Restart **one** relay replica at a time; players reconnect through the CDN.
3. One feed: check `ingest_live_subscribers` and the ingest owner of the feed's lease (`lease:ingest:feed:<id>` in Redis).
4. Do not touch Redpanda, ASR or the API to fix audio. The audio path does not use them.

## Latency high

1. Client or server? `air_to_ear_seconds` is client-reported. Split it by rendition on the dashboard: `d60` is expected to sit about 60 s higher and is excluded by the reporting client.
2. CDN: check edge cache hit ratio and origin shield health; blocking playlist p95 (`relay_blocking_wait_seconds`) should be ≤ 0.4 s.
3. Recent release? Compare against `tools/latency` (`make latency`) on staging. That harness is the reference: p50 < 3 s, p95 < 6 s through 4G throttling.
4. A regional network issue (one carrier) shows as latency only on the affected clients. Note it in the incident and don't roll back.

Fallback (OPEN_QUESTIONS #2): if LL-HLS cannot meet p95 < 6 s on cellular, WebRTC for premium on the top 20 feeds is the documented plan. It is a product decision, not an incident action.

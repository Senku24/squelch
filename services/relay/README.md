# relay

The live relay: it reads each legal-live feed's Opus frames straight from the ingest instance that owns the feed, places them on a wall-clock timeline, and serves LL-HLS through signed URLs to the CDN. The authoritative spec is [`contracts/relay.md`](../../contracts/relay.md). Audio never waits on AI: nothing here touches ASR, Kafka or object storage.

```
Postgres feed.legal_status ─┐ every 10 s
Redis lease:ingest:feed:{id} ─┤
                              ▼
ingest /internal/v1/feeds/{id}/live ──► upstream ──► packager ──► track (120 s ring) ──► origin ──► CDN
         (livestream records)          (reconnect)  (timeline,     opus + aac              /v1/live/...
                                                     fMP4, ffmpeg)
```

## Packages

| Package | Role |
| --- | --- |
| `internal/feedset` | Reads `feed.legal_status = 'live'` every `RELAY_FEED_REFRESH`; starts a packager + upstream per live feed and stops feeds that are no longer live (kill switch). A Postgres outage keeps the current set. |
| `internal/upstream` | Resolves the owner from the Redis lease, dials `livestream.Dial` with `INTERNAL_TOKEN`, reconnects after 3 s without a record with 200 ms → 2 s backoff, rediscovering the owner each time. |
| `internal/timeline` | 20 ms slots on unix-ms media time. First frame of a carrier at the first free slot ≥ arrival + 200 ms; later frames contiguous; late frames re-anchor; gaps are silence. Publishes a 400 ms part when the wall clock passes its end + jitter. |
| `internal/packager` | Per feed: Opus packets unchanged into fMP4 (timescale 48000, 960 ticks/frame); AAC-LC fallback by decoding Opus and piping PCM through one long-lived ffmpeg (16 kHz mono 32 kbps, ADTS). |
| `internal/mp4` | Minimal CMAF muxer: `ftyp`+`moov` (`Opus`/`dOps` or `mp4a`/`esds`) and `moof`+`mdat` fragments, plus a parser used by tests. |
| `internal/track` | 120 s in-memory ring of parts per codec with blocking waits. Nothing on disk. |
| `internal/origin` | `/v1/live/{feed}/{rt\|d60}/{token}/…` with `urlsign` verification, LL-HLS playlists, blocking reloads, preload-hint parts, d60 delay, CORS and cache headers. |
| `internal/aacenc` | ffmpeg process + ADTS splitter. |
| `internal/e2e` | In-process end-to-end test: fake ingest (real Opus tone) + miniredis + feed set + origin + HTTP player. |

## Behaviour worth knowing

- **Starting vs continuing.** `master.m3u8` and a media playlist without `_HLS_msn` need `now ≤ exp`. Blocking reloads, parts, segments and `init.mp4` are accepted until `exp + 1 h`. Bad or expired tokens are `403`; a feed that isn't live is `404`.
- **d60** lists 15 whole segments that ended at least 60 s ago and returns `404` for anything newer, including all parts. It advertises `CAN-BLOCK-RELOAD=YES` so players reload with `_HLS_msn` (a continuing request) and keep playing past the 5-minute grant expiry. Before the first segment is 60 s old, the d60 playlist is `503`.
- **Blocking** requests wait at most 6 s (3 × target duration), then `503`. A part request blocks only if the part is due within that window; otherwise `404`.
- **AAC fallback** starts on a segment boundary and restarts with backoff (1 s → 30 s) if ffmpeg stalls or exits. Its parts are whole 64 ms frames (6 or 7 per 400 ms), so `PART-TARGET=0.448` and `PART-HOLD-BACK=1.344` on `aac.m3u8`. Without ffmpeg, `aac.m3u8` is `503` and Opus is unaffected.
- **Responses** carry `Access-Control-Allow-Origin: *`, `X-Squelch-Feed`, `X-Squelch-Rendition`, and `X-Squelch-Latest-Msn` on playlists.

## Metrics

Contract: `relay_parts_published_total{feed,codec}`, `relay_late_frames_total{feed}`, `relay_silence_frames_total{feed}`, `relay_upstream_connected{feed}`, `relay_requests_total{kind,code}`, `relay_blocking_wait_seconds`.
Extras: `relay_dropped_frames_total{feed,reason}`, `relay_aac_encoder_restarts_total{feed}`, `relay_timeline_skips_total{feed}`, `relay_feeds_served`, `relay_feed_refresh_errors_total`.

`/metrics`, `/healthz` and `/readyz` are on `RELAY_METRICS_ADDR`; `/healthz` and `/readyz` are also on `RELAY_ADDR` for the load balancer. Ready means the feed set was read from Postgres at least once and Redis answers.

## Run and test

Needs cgo and libopus (`brew install opus`, Alpine `opus-dev`); ffmpeg is optional (AAC fallback and the decode checks in tests).

```
cp .env.example .env   # then export the variables
go run ./cmd/relay
go test -race ./...    # no hardware, Postgres or network; ffmpeg checks skip when absent
```

Container: `docker build -f services/relay/Dockerfile .` from the repository root.

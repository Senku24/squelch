# Load tests (WP15)

Go CLI for the two WP15 load tests. Both use **open-loop** arrivals: requests and connections are scheduled from the profile, never from the previous response, and latency is measured from each request's *intended* start time, so a slow server cannot hide behind a slow generator (no coordinated omission). If the generator itself cannot keep up (more than `--max-in-flight` requests open), the extra arrivals are counted as `saturated` and the run fails as invalid.

Each run prints a summary and writes `report.json` and `summary.txt` to `--out`. Exit status: `0` all SLO checks pass, `1` a check failed, `2` usage or setup error.

## `loadtest cdn`: listener spike on one feed (ACCEPTANCE C8)

```sh
cd tools/loadtest
# Synthetic: push-notification spike, 50 → 5,000 req/s (100x) over 30 s, 3 min hold, decay.
go run ./cmd/loadtest cdn --api http://localhost:8080 --cdn-base https://cdn.staging.example \
  --profile push --base-rps 50 --mult 100 --origin-metrics http://relay-internal:9112/metrics

# Replay a CDN access log at 100x, real time.
go run ./cmd/loadtest cdn --stream-url "$GRANT_URL" --replay cdn.log --multiplier 100 \
  --origin-metrics http://relay-internal:9112/metrics
```

- **Target.** `--stream-url` is a `StreamGrant.url` (`…/v1/live/{feed}/{rendition}/{token}/opus.m3u8`). Without it, `--api` + `--feed` mints a session and fetches a grant. `--cdn-base` rewrites the host so traffic goes through the CDN rather than the origin.
- **Synthetic mix.** Polls the live playlist every 400 ms and spreads arrivals over blocking reloads (`_HLS_msn`), preload-hinted parts, published parts, segments, session-start playlists and `init.mp4` (`--mix part_hint=30,playlist_block=40,…`). A `d60` grant uses playlists, segments and init only.
- **Replay.** Log lines are `<offset_ms|RFC3339> <path>` or JSON `{"t_ms"|"ts", "path"}`. Each request is replayed `--multiplier` times, spread over `--jitter`. Paths are rewritten to the current grant's token, and media sequence numbers are shifted so that the log's first msn lands on today's live edge (scaled by `--speed`).
- **Profiles.** `push`, `const`, or a custom piecewise-linear `0s:50,30s:5000,5m:5000,6m:50`. `--poisson` (default) models independent listeners.

| Check | Default | Source |
| --- | --- | --- |
| `error_rate` | ≤ 0.1% | BACKEND §7, 99.9% availability |
| `generator_saturated` | 0 | the run is invalid otherwise |
| `media_p95` / `media_p99` (parts, segments, init) | ≤ 400 ms / ≤ 1 s | keeps air-to-ear p95 < 6 s |
| `playlist_p95` (non-blocking) | ≤ 300 ms | BACKEND §7 API p95 |
| `blocking_p99` | ≤ 6.5 s | relay.md: hold ≤ 3 × target duration |
| `origin_growth` (with `--origin-metrics`) | ≤ 3x | C8: the origin request rate stays flat while clients grow 100x |

The report also counts CDN cache hits (`CF-Cache-Status`, `X-Cache`, `Age`) and lists per-window client and origin request rates. If no cache headers appear at all, the summary warns that the run probably hit the origin directly.

## `loadtest ws`: WebSocket fan-out to 50k

```sh
ulimit -n 200000
go run ./cmd/loadtest ws --api https://api.staging.example --conns 50000 --connect-rate 1000 \
  --hold 3m --api-metrics http://api-internal:9113/metrics --local-addr 10.0.0.11 --local-addr 10.0.0.12
```

- **Tokens.** Pass `--token-file` (one access token per line), or let it mint `--sessions` anonymous sessions via `POST /v1/session`. Connections share the tokens round-robin.
- **Each connection** subscribes to a bbox (`--bbox w,s,e,n`, repeatable, default SFO), plus optional `--feed` (up to 3) and `--aircraft`, and pings every 20 s as the contract requires.
- **Measured.** Connect and subscribe latency; messages by type; positions per bbox subscription per second; and the **end-to-end positions delay** = receive time − message `t` − the subscription's `delay_seconds` (so free 60 s delayed subscriptions are measured fairly). Also pong RTT, server error codes and close codes, and client heap.
- **With `--api-metrics`:** peak `ws_connections`, RSS growth per connection, and `ws_messages_dropped_total` by type. The shed-order check fails if positions were dropped while captions were flowing and none were dropped (C8: shed captions first, then positions, never audio).
- **One host tops out** at about 28k–60k connections per destination because of ephemeral ports. Add `--local-addr` source IPs, or run several generators with `--conns` split between them.

| Check | Default | Source |
| --- | --- | --- |
| `connect_success` | ≥ 99.9% | BACKEND §7 |
| `connect_p95` | ≤ 3 s | pre-scaled WS tier |
| `unexpected_disconnects` | ≤ 0.1% | — |
| `positions_rate` | ≥ 0.9 /s per bbox | websocket.md: 1 Hz |
| `position_delay_p95` / `p99` | ≤ 2 s / ≤ 5 s | map keeps pace with audio |
| `shed_order` (with `--api-metrics`) | captions before positions | C8 |

Clock skew between the generator and the API adds directly to the positions delay. Run NTP/chrony on generator hosts.

## Environment

| Variable | Used by | Meaning |
| --- | --- | --- |
| `LOADTEST_API_URL` | cdn, ws | API base URL |
| `LOADTEST_STREAM_URL`, `LOADTEST_D60_STREAM_URL` | cdn | stream grants |
| `LOADTEST_FEED` | cdn | feed for `--api` grants |
| `LOADTEST_CDN_BASE` | cdn | CDN origin to rewrite grants to |
| `LOADTEST_ORIGIN_METRICS` | cdn | relay `/metrics` |
| `LOADTEST_TOKEN_FILE` | ws | access tokens |
| `LOADTEST_API_METRICS` | ws | API `/metrics` |

Tests: `go test ./...` covers the histogram, the profiles and open-loop driver, log parsing and rewriting, the Prometheus parser, and both runners against in-process fakes.

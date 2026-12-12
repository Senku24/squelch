# fusion

ADS-B fusion daemon (WP7). Turns raw fixes from our own receivers and adsb.lol into smoothed 1 Hz positions with phase of flight, drops block-listed aircraft before anything is stored, writes the `aircraft_position` hypertable and publishes `positions.fused` ([contracts/events.md](../../contracts/events.md)).

```
edge readsb ─▶ ingest ─▶ positions.raw (source=own) ─┐
adsb.lol ─▶ fusion poller (one leader) ─▶ positions.raw (source=adsblol) ─┤
                                                      ▼
                          fusion consumer group (partitioned by icao24)
                 block list ─▶ dedupe ─▶ Kalman ─▶ phase ─▶ 1 Hz grid
                                   ├─▶ positions.fused (API WebSocket, follow, events)
                                   └─▶ aircraft_position (then commit offsets)
```

| Concern | How |
| --- | --- |
| Sources | Own receivers via ingest. adsb.lol (`x-api-key`, `/v2/lat/{lat}/lon/{lon}/dist/{nm}`) for `ADSBLOL_AREAS`, polled round robin within `ADSBLOL_DAILY_BUDGET` (default 7200/day ⇒ one request every 12 s). Only one instance polls (Postgres advisory lock); its fixes go through `positions.raw`, so partition ownership routes every aircraft to one consumer. OpenSky, airplanes.live, adsb.fi and ADS-B Exchange hosts are refused at startup. |
| Outages | Circuit breaker: 3 consecutive failures open it for `ADSBLOL_BREAKER_COOLDOWN` (30 s), doubling per failed probe up to 10 min; 429 honours `Retry-After`. Own-receiver coverage never depends on adsb.lol. |
| Dedupe | Per icao24 by time: fixes within 50 ms are duplicates (several receivers), older fixes are out of order, adsb.lol fixes within 5 s of an own fix are superseded (own receivers win). |
| Smoothing | Constant-velocity Kalman filter in a local tangent plane (position σ 30 m, velocity σ 2 m/s from the aircraft's report) plus a vertical filter (25 ft, ~150 fpm). Jumps beyond 3 km + 3σ are outliers; three in a row restart the track. A gap over `FUSION_STALE_AFTER` (60 s) restarts it. Simulated 40 m noise comes out at ~7 m RMS. |
| 1 Hz grid | One row per aircraft per whole second: the filter state at that second, so all aircraft share a grid (replay alignment, WP9) and replays produce the same keys (`ON CONFLICT DO NOTHING`). A batch of fixes (catch-up) still yields every second. |
| Phase | `ground`, `takeoff`, `climb`, `cruise`, `descent`, `approach`, `landing` (or `unknown` without altitude) from on-ground bit, ground speed, height above the nearest airport and vertical rate; airborne changes need 2 agreeing fixes, ground transitions are immediate. |
| Privacy | `blocked_aircraft` (by icao24, or registration via the registry or adsb.lol's `r`) is loaded before the first fix and refreshed every `BLOCKLIST_REFRESH`. Blocked fixes are dropped on the way in, on the way out and in the adsb.lol poller; adsb.lol LADD/PIA-flagged aircraft are dropped too. Newly blocked aircraft lose their stored history (`DELETE` from `aircraft_position`). |
| LADD | Nightly at `LADD_REFRESH_AT` UTC, `LADD_SOURCE` (https URL or file; CSV with `icao24`/`mode_s_code_hex` and/or `registration`/`n_number`) replaces the `source='ladd'` rows. Owner and privacy requests are untouched. An import that would drop over 10% of the current LADD rows is refused (a truncated file must never unblock aircraft). |
| Durability | Publish first (the live map never waits on Postgres), then write, then commit offsets. While Postgres is down rows wait in memory (bounded, 200k) and offsets stay uncommitted. |
| Registry | Type and emitter category from `aircraft` are attached to fused positions; missing registry fields are completed from adsb.lol metadata (existing values are never overwritten). |

## Metrics (`FUSION_METRICS_ADDR`, default 127.0.0.1:9114)

`fusion_positions_in_total{source,result}`, `fusion_positions_written_total`, `fusion_positions_published_total`, `fusion_write_errors_total`, `fusion_pending_rows`, `fusion_tracks_active`, `fusion_tick_seconds`, `consumer_lag_messages{group,topic}`, `adsblol_requests_total{result}`, `adsblol_breaker_state`, `adsblol_poller_leader`, `adsblol_positions_total{result}`, `blocklist_size`, `blocklist_refresh_total{result}`, `blocked_positions_purged_total`, `ladd_import_total{result}`, `aircraft_registry_upserts_total`. `/healthz` liveness, `/readyz` checks Postgres, Kafka and that the block list is loaded.

## Run

```sh
make dev                                   # compose runs fusion; adsb.lol off unless ADSBLOL_AREAS is set
cd services/fusion && go test -race ./...  # unit tests
FUSION_E2E=1 FUSION_TEST_DATABASE_URL=postgres://squelch:squelch@localhost:55432/squelch?sslmode=disable \
  go test -count=1 -v ./...                # store + acceptance against the local stack (also in make e2e-stack)
```

Every variable is listed in [.env.example](.env.example).

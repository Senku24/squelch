# squelch-edge

The daemon that runs on each receiver box (WP4, `contracts/edge-protocol.md`). It does the following for every airband channel:

1. Reads raw AM audio from its own SDR (`rtl_fm` / `rx_fm` from SoapySDR, one process per channel, SDR squelch off).
2. Applies an adaptive squelch.
3. Encodes Opus (16 kHz mono, 24 kbps VBR, 20 ms frames).
4. Writes every frame to a 72 h on-disk ring buffer.
5. Streams carriers live to ingest over mTLS.

After an outage it backfills exactly the frames the cloud missed. It also forwards ADS-B from a local readsb/dump1090.

Audio comes **only from our own receivers**. Nothing here reads a third-party stream.

```
SDR ─ rtl_fm ─┐ PCM 16 kHz                        ┌─ ring buffer (72 h, crc32c records)
              ├─ sample clock ─ squelch ─ opus ───┤
SDR ─ rx_fm ──┘  (anchor + n×20 ms)               └─ uplink ── wss + mTLS ──► ingest
readsb aircraft.json ─────────────────────────────────┘   ▲ backfill PUT (chained Ogg Opus)
```

## Run

```sh
go build -o squelch-edge ./cmd/squelch-edge
./squelch-edge -config deploy/edge.example.yaml -check   # validate a config
./squelch-edge -config /etc/squelch-edge/edge.yaml        # run (JSON logs to stderr)
./squelch-edge -version
```

The daemon needs libopus. Install it with `apt install libopus-dev` or `brew install opus`.

To install on a receiver:

1. Copy `deploy/squelch-edge.service` to `/etc/systemd/system/`.
2. Copy a site config to `/etc/squelch-edge/edge.yaml`.
3. Run `systemctl enable --now squelch-edge`.

The unit is `Type=notify` with `WatchdogSec=30`. The daemon pings the watchdog only while every feed pipeline has produced a frame or restarted its input within the last minute, so a wedged pipeline gets restarted.

Local development needs no radio. Run `go run ./tools/simulator raw scenarios/normal_tower.yaml` and point feeds at it with `input: {kind: tcp, addr: 127.0.0.1:7600}` (feed *i* is on port 7600+*i*). The ADS-B decoder is at `http://127.0.0.1:8080/data/aircraft.json`.

## Behaviour

| Area | Rule |
| --- | --- |
| Timestamps | Sample clock: `anchor + n × 20 ms` per feed, so audio time follows the radio and not scheduling jitter. The clock re-anchors to the system clock only while the squelch is closed and the drift exceeds `max_clock_drift_ms`. |
| Squelch | Adaptive noise floor. It opens after 2 frames over floor + 8 dB (40 ms pre-roll) and closes 300 ms after the level falls under floor + 5 dB; the close timestamp is the end of the last loud frame. Per-feed overrides come from config, `welcome` or `set_squelch`. |
| Stuck carrier | A carrier still open after 60 s is force-closed (`forced_resquelch`). Thresholds then rise 3 dB (max +15) and `stuck_squelch` goes into health. One step decays after 10 quiet minutes. |
| Seq | Every encoded frame takes the next seq, whether it was sent live or not. Seq and time continue across restarts from the ring buffer. |
| Offline | Frames that cannot be sent, plus sent frames left unacknowledged when a session drops, become pending ranges (saved in `state.json`). The next session offers them. The edge uploads exactly the sub-ranges the cloud requests: one chained Ogg Opus file per range, with 3 attempts. |
| Health | Sent every 5 s with per-feed SNR, squelch duty, noise floor, stuck flag and offset, plus CPU temperature, free disk, uptime and chrony clock offset. |
| Commands | `resquelch`, `restart_feed`, `set_squelch` (validated) and `reboot` (only with `allow_reboot: true`). Commands never block the uplink. |
| Retention | Ring segments rotate every 10 min or 16 MiB. They are pruned at `retention_h` (72) or `ring_max_mb`, whichever comes first. A torn tail is truncated on start. |

## Endpoints (`metrics_addr`, default 127.0.0.1:9108)

- `GET /metrics` serves Prometheus metrics:
  - per feed: `feed_squelch_duty_ratio`, `feed_snr_db`, `feed_noise_floor_dbfs`, `feed_squelch_offset_db`, `feed_stuck_squelch`, `feed_last_frame_age_seconds`;
  - counters: `squelch_edge_*_total` for input frames, encoded, sent, pending, backfill, carriers, forced re-squelches, input restarts, ring errors, sessions, dial failures and queue overflows;
  - gauges: `squelch_edge_connected`, `squelch_edge_clock_offset_ms`, `squelch_edge_healthy`.
- `GET /healthz` reports pipeline liveness, and `GET /readyz` reports whether the edge is connected to ingest.
- `GET /debug/snapshot` returns the full state as JSON, including recent carriers.

## Tests

```sh
go test -short ./...      # unit tests (make test)
go test ./e2e/            # acceptance against the simulator + reference sink (make e2e)
```

`e2e/` builds the simulator and runs it in raw mode. That mode serves PCM per feed plus readsb JSON, and starts the scenario clock once the daemon is connected. The tests stream to the in-process reference sink through a TCP proxy that can cut the network. They check the three WP4 acceptance criteria:

- **Carriers reach ingest.** There is one carrier per ground-truth transmission: it opens within 300 ms of the transmission start and closes within the squelch tail plus hang. Every encoded frame arrives exactly once, with one trace id per carrier, ADS-B for every aircraft, and health and metrics.
- **2 minute network cut.** The edge keeps squelching. The cloud ends up holding every ring-buffer frame exactly once (live or backfilled), and the backfill covers only the outage.
- **Stuck carrier.** It is force-closed 60 s after opening with `forced_resquelch`, health reports `stuck_squelch`, the offset is +3 dB, the other feed is unaffected, and the feed recovers after the carrier drops.

Environment variables:

- `SQUELCH_SIM_TTS`: `say`, `espeak-ng` or `synth`.
- `SQUELCH_EDGE_E2E_SPEED`: default 10.
- `SQUELCH_EDGE_E2E=0`: skip the e2e tests.

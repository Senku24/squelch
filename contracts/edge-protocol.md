# Edge-to-cloud protocol

Between the edge daemon on each receiver box and the ingest service.

## Transport

- WebSocket over TLS 1.3 with **mutual TLS**. The client certificate is issued by our edge CA during provisioning; its SHA-256 fingerprint identifies the `receiver` row. Revoked receivers are rejected at handshake.
- Endpoint: `wss://ingest.squelch.example/v1/edge`.
- Binary frames: 1-byte frame type + CBOR-encoded body (a map keyed by the field names below; audio payload as a byte string). JSON allowed in dev (`?enc=json`): one WebSocket text frame per message, `{"type": "<frame name>", "body": {...}}`, byte strings base64 (standard alphabet).
- Timestamps (`*_ms`) are Unix epoch milliseconds from the receiver clock.
- One connection per receiver; it multiplexes all feeds on that receiver.

## Frames (edge → cloud)

| Type byte | Name | Body |
| --- | --- | --- |
| 0x01 | `hello` | `receiver_id`, `fw_version`, `feeds` [{`feed_id`, `frequency_khz`}], `clock_source` (`gps` \| `ntp`), `clock_offset_ms` |
| 0x02 | `carrier_open` | `feed_id`, `ts_ms`, `rssi_dbfs`, `trace_id` (optional, 32 lowercase hex: one per transmission, minted at the edge, carried through ingest into Redpanda headers and logs) |
| 0x03 | `audio` | `feed_id`, `seq` (uint32 per feed, wraps; every encoded frame takes the next seq, sent live or not, so a gap after a reconnect is the outage), `start_ts_ms`, `opus` (20 ms Opus frame, 16 kHz mono, 24 kbps VBR) |
| 0x04 | `carrier_close` | `feed_id`, `ts_ms`, `reason` (optional): `squelch` \| `forced_resquelch` \| `command` |
| 0x05 | `health` | every 5 s: `feeds` [{`feed_id`, `snr_db`, `squelch_duty` (fraction of the last 5 s interval with carrier open), `noise_floor_dbfs`, `stuck_squelch` (bool, a forced re-squelch happened and the raised threshold is still applied), `squelch_offset_db` (dB currently added to the open threshold)}], `cpu_temp_c`, `disk_free_mb`, `uptime_s`, `clock_offset_ms` |
| 0x06 | `adsb` | `messages`: batch of decoded messages [{`icao24`, `ts_ms`, `lat`, `lon`, `alt_ft`, `gs_kt`, `track_deg`, `vrate_fpm`, `squawk`, `callsign`, `on_ground`}], max 500 per frame |
| 0x07 | `backfill_offer` | `ranges` [{`feed_id`, `from_ms`, `to_ms`}] available in the ring buffer that the cloud has not acknowledged. Ranges are half-open: a frame belongs to `[from_ms, to_ms)` when its `start_ts_ms` does |
| 0x08 | `backfill_done` | `upload_id`, `feed_id`, `from_ms`, `to_ms`, `bytes`, `sha256` (of the uploaded file; `bytes: 0` and the SHA-256 of empty input when the range holds no frames and nothing was uploaded) |

## Frames (cloud → edge)

| Type byte | Name | Body |
| --- | --- | --- |
| 0x81 | `welcome` | `server_time_ms`, `config`: {`feeds` [{`feed_id`, `open_above_noise_db`, `close_above_noise_db`, `hang_ms`}], `adsb_batch_interval_ms`} |
| 0x82 | `ack` | `feed_id`, `through_seq` (every 2 s) |
| 0x83 | `backfill_request` | `upload_id`, `feed_id`, `from_ms`, `to_ms`, `put_url` (presigned, 15 min) |
| 0x84 | `command` | `name`: `resquelch` \| `restart_feed` \| `set_squelch` \| `reboot`, `feed_id`, `args` |

## Rules

- **Live is lossy:** no retransmission of `audio`. Gaps in `seq` are logged and counted.
- **Ring buffer:** the edge keeps 72 h of Opus frames per feed on disk with an index by time. On reconnect it sends `backfill_offer`; the cloud answers with `backfill_request` for missing ranges; the edge uploads an OGG/Opus file to `put_url`, then sends `backfill_done`. Backfill is stored with `source='backfill'` and never enters the live relay.
- **What the edge offers:** every range of frames the cloud has not acknowledged: frames encoded while disconnected, frames dropped from a full send queue, and frames sent live but unacknowledged when a connection ended. Offers are persisted, so they survive a daemon restart, and are repeated on every reconnect until settled.
- **What the cloud requests:** only the parts of an offered range it does not already hold (live or earlier backfill), so a range the cloud partly has comes back as one or more smaller requests. The cloud sends every `backfill_request` for an offer before it acknowledges any audio sent after that offer. The edge treats an offered range that got no request by the time such an ack arrives as settled, and a requested range as settled once its upload is done.
- **Backfill file:** a chained Ogg Opus file (RFC 7845), one logical stream per run of consecutive frames (each frame starts 20 ms after the previous one and has the next `seq`). Each stream's OpusTags carries `SQUELCH_FEED_ID=<feed_id>`, `SQUELCH_START_MS=<start_ts_ms of its first packet>` and `SQUELCH_FIRST_SEQ=<seq of its first packet>`, so every packet's time and seq are exact without padding silence. `packages/edgekit/backfill` builds and parses it. Upload with HTTP `PUT`, `Content-Type: audio/ogg`, retried up to 3 times while the URL is valid.
- **Squelch:** carrier detection with hysteresis (open at noise floor + 8 dB, close at + 5 dB, 300 ms hang time). A carrier open longer than 60 s is a stuck squelch: the edge closes the carrier (`carrier_close` with `reason: forced_resquelch`), raises the threshold by 3 dB and reports `stuck_squelch: true` and `squelch_offset_db` in `health`. A `resquelch` command does the same immediately.
- **Order:** the first frame on a connection is `hello`; the cloud answers `welcome` before anything else. `audio` for a feed is only sent between that feed's `carrier_open` and `carrier_close`. Every `feed_id` must be listed in `hello`.
- **Reference cloud side:** `packages/edgekit/sink` implements the cloud end of this protocol for tests (used by `tools/simulator` and the edge daemon tests); `packages/edgekit/proto` is the Go encoding shared by edge, ingest and simulator.
- **Clock:** GPS-disciplined preferred; NTP otherwise. `clock_offset_ms` over 500 triggers a warning; ingest corrects timestamps by the reported offset.
- **Reconnect:** exponential backoff with full jitter, 1 s to 60 s.
- **Cloud close codes:** `1008` policy violation (first frame not `hello`, `receiver_id` does not match the certificate, second `hello`); `1011` storage failure (nothing after the last `ack` is stored: reconnect and backfill); `1013` try again later (database, lease store or upload registry unavailable, or ingest backlog); `1001` replaced by a newer session from the same receiver; `4409` a declared feed is owned by another ingest instance. Every one of them means: reconnect with the backoff above and offer what is unacknowledged.
- **Security:** certificates rotate every 90 days via an authenticated renewal endpoint; private keys never leave the box (TPM where available).

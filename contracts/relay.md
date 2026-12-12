# Live relay contract (ingest → relay → players)

The live relay packages each live feed as LL-HLS and serves it to players through the CDN. Audio never waits on AI. The relay reads live frames straight from ingest. Backfilled audio never reaches the relay.

## 1. Feed ownership (Redis)

Ingest takes a lease per feed before it accepts audio for that feed:

| Key | Value | TTL |
| --- | --- | --- |
| `lease:ingest:feed:{feed_id}` | JSON `{"instance": "<ingest instance id>", "live_url": "http://<host>:<port>"}` | 10 s, renewed every 3 s by the owner |

- Ingest takes and renews the lease with a compare-and-set on `instance`, using `SET NX PX` and a Lua renew script.
- A session that cannot get the lease for one of its declared feeds is closed with WebSocket status **4409** (`feed owned by another ingest instance; retry`). The edge reconnects with backoff, by which time the old owner has released the lease or it has expired.
- On session end the owner deletes the lease only if it still holds it.

## 2. Internal live stream (ingest → relay)

```
GET {live_url}/internal/v1/feeds/{feed_id}/live
Authorization: Bearer {INTERNAL_TOKEN}
```

**Responses**

- `401`: bad token.
- `409`: this instance does not own the feed.
- `200`: `Content-Type: application/vnd.squelch.live`. The body is an endless stream of records until the client disconnects or ingest loses the lease. When ingest loses the lease it ends the body.

**Record layout.** All integers are big-endian.

| Field | Size | Meaning |
| --- | --- | --- |
| kind | u8 | `1` open, `2` audio, `3` close, `4` heartbeat |
| seq | u32 | Edge seq (audio); 0 otherwise |
| ts_ms | i64 | Edge `start_ts_ms` (audio), carrier `ts_ms` (open/close), ingest wall clock (heartbeat) |
| len | u16 | Payload length |
| payload | len | Opus packet (audio), trace_id ASCII (open), close reason ASCII (close), empty (heartbeat) |

**Rules**

- Only live frames are sent, in arrival order. Backfill is never sent.
- If the stream connects mid-carrier, it starts with a synthetic `open` for that carrier, so every `audio` record falls between an `open` and a `close`.
- A heartbeat goes out every second, so the relay can tell a quiet feed from a dead connection. The relay reconnects after 3 s without a record. It rediscovers the owner from the lease, with backoff from 200 ms up to 2 s.
- The Go implementation is `packages/edgekit/livestream`.

## 3. Packaging

**Timeline.** Each feed has one continuous wall-clock timeline, built as follows:

- Media time *T* is unix ms.
- Gaps between carriers are filled with silence, so segments come out on time whether or not anyone is talking.
- When a carrier opens, its first frame goes in the first free 20 ms slot at or after `arrival + jitter` (jitter = 200 ms).
- Later frames of that carrier follow contiguously in steps of 20 ms.
- If a frame arrives after its slot has been published, the carrier re-anchors at the next free slot.

**Layout**

- Segments are 2 s and parts are 400 ms (`PART-TARGET=0.4`).
- Segment *n* covers [*n*·2000, (*n*+1)·2000) ms of media time, so `msn = floor(T / 2000)`.
- Part *i* of segment *n* covers [*n*·2000 + *i*·400, +400).
- The relay publishes a part once the wall clock passes its end plus the jitter.

**Two codec variants per rendition**

| Variant | Codec | Container |
| --- | --- | --- |
| `opus` | The original Opus packets, unchanged (16 kHz mono, about 24 kbps). Silence is a fixed Opus silence packet. | fMP4. Timescale 48000; each frame is 960 ticks. `Opus` sample entry with `dOps`. |
| `aac` | Decoded Opus re-encoded as AAC-LC, 16 kHz mono, 32 kbps. This is the fallback for players without Opus-in-fMP4. | fMP4. Timescale 16000; each frame is 1024 ticks. `mp4a` with `esds`. Part and segment boundaries fall on the AAC frame at or after the nominal time. |

**Retention.** The relay keeps 120 s of segments per feed in memory (60 s delay plus a 60 s window). It holds nothing on disk. Archive and replay come from ingest's object storage (WP9).

## 4. Public origin

**URLs**

```
/v1/live/{feed_id}/{rendition}/{token}/master.m3u8        multivariant: opus + aac variants
/v1/live/{feed_id}/{rendition}/{token}/{codec}.m3u8       media playlist (StreamGrant.url = opus, fallback_url = aac)
/v1/live/{feed_id}/{rendition}/{token}/{codec}/init.mp4
/v1/live/{feed_id}/{rendition}/{token}/{codec}/{msn}.m4s          full segment
/v1/live/{feed_id}/{rendition}/{token}/{codec}/{msn}.{part}.m4s   part (rt only)
```

`rendition` is `rt` or `d60`, `codec` is `opus` or `aac`, and `token` is `{exp}.{sig}`.

**Signing.** Implemented in `packages/edgekit/urlsign`.

- `sig = base64url_nopad(HMAC-SHA256(K_rendition, "{feed_id}/{rendition}/{exp}"))`, truncated to 32 characters.
- `K_rendition = HMAC-SHA256(URL_SIGNING_KEY, "squelch-live/" + rendition)`. Because the key differs per rendition, an `rt` and a `d60` token for the same feed are not interchangeable.
- The origin accepts `URL_SIGNING_KEY_CURRENT` or `URL_SIGNING_KEY_PREVIOUS`, which allows key rotation without cutting playback.
- The API issues `exp = now + 300 s` (`StreamGrant.expires_at`).

**Validity**

- **Starting a session** means a request for `master.m3u8`, or a media playlist without `_HLS_msn`. It needs `now ≤ exp`.
- **Continuing a session** means a blocking playlist reload (with `_HLS_msn`), a part, a segment or `init.mp4`. It is allowed while `now ≤ exp + 3600 s`. A player started from a fresh grant therefore keeps playing without swapping URLs.
- The kill switch and the tier still apply. Every request also checks that the feed's `legal_status = 'live'`. The relay refreshes that status every 10 s, so playback of a disabled feed ends within 60 s, as L3 requires.
- An invalid or expired signature returns `403`. A feed that isn't live, or that the relay doesn't serve, returns `404`.

**Playlists**

`rt` media playlist (LL-HLS, RFC 8216bis):

```
#EXTM3U
#EXT-X-VERSION:9
#EXT-X-TARGETDURATION:2
#EXT-X-PART-INF:PART-TARGET=0.4
#EXT-X-SERVER-CONTROL:CAN-BLOCK-RELOAD=YES,PART-HOLD-BACK=1.2
#EXT-X-MEDIA-SEQUENCE:{first msn}
#EXT-X-MAP:URI="opus/init.mp4"
#EXT-X-PROGRAM-DATE-TIME:{segment start, ISO 8601 ms}
#EXT-X-PART:DURATION=0.4,URI="opus/{msn}.0.m4s",INDEPENDENT=YES
…
#EXTINF:2.000,
opus/{msn}.m4s
…
#EXT-X-PRELOAD-HINT:TYPE=PART,URI="opus/{next msn}.{next part}.m4s"
```

- The playlist lists the last 30 s of segments. Parts are listed for the last 3 segments and the segment in progress.
- **Blocking reload.** `?_HLS_msn=N[&_HLS_part=M]` holds the response until that part exists. The wait is at most 3 × the target duration; after that the relay returns `503`.
- **Preload hint.** A request for the hinted part blocks until the part is published.
- `Cache-Control`:
  - blocking playlist: `max-age=1`;
  - parts and segments: `max-age=120, immutable`;
  - `init.mp4`: `max-age=86400`;
  - playlist without `_HLS_msn`: `no-cache`.
- Every response carries `Access-Control-Allow-Origin: *`.

`d60` media playlist (regular HLS, no parts):

- It contains only segments that ended at least 60 s ago: `(msn+1)·2000 ≤ now − 60000`. It has 15 segments and `#EXT-X-TARGETDURATION:2`.
- The origin returns `404` for a `d60` request for any segment or part newer than that line. A `d60` token never yields real-time audio.

**Headers and metrics**

- Every response carries `X-Squelch-Feed`, `X-Squelch-Rendition`, and `X-Squelch-Latest-Msn` on playlists.
- The relay exports these Prometheus metrics:
  - `relay_parts_published_total{feed,codec}`
  - `relay_late_frames_total{feed}`
  - `relay_silence_frames_total{feed}`
  - `relay_upstream_connected{feed}`
  - `relay_requests_total{kind,code}`
  - `relay_blocking_wait_seconds`

## 5. Latency measurement (WP5 harness)

- Air time is the edge `start_ts_ms` of the first frame of a beep.
- Ear time is when a player playing at the live edge (`PART-HOLD-BACK` behind the newest part) outputs the beep's first sample.
- The harness exports `air_to_ear_seconds` as a histogram.
- It passes at p50 < 3 s and p95 < 6 s through the throttled 4G profile:
  - 150 ms RTT with ±40 ms jitter;
  - 1.5 Mbps down / 0.75 Mbps up;
  - 0.5% packet delay spikes of 300 ms.

# Latency harness (WP5)

Measures **air-to-ear latency** of the live relay as `contracts/relay.md` §5 defines it, and gates it at **p50 < 3 s and p95 < 6 s** through a throttled 4G profile.

- **Air time:** the edge `start_ts_ms` of a beep's first frame. The simulator logs it.
- **Ear time:** when a player at the live edge outputs the beep's first sample. The player sits `PART-HOLD-BACK` behind the newest part.

```
simulator --beep-every 5s ──edge protocol──▶ ingest ──live stream──▶ relay (LL-HLS) ──[4G throttle]──▶ headless player
     │ beeps.jsonl (air_ms)                                                                                   │ Goertzel onsets (ear time)
     └──────────────────────────────────────────── match by frequency ◀───────────────────────────────────────┘
```

## Run it against the local stack

```sh
make dev       # postgres, redis, redpanda, minio, ingest, relay (+ migrations and the dev seed)
make latency   # about 2 minutes; exit 0 = pass
```

`make latency` does four things:

1. Builds the simulator and the harness into `.latency/`.
2. Pauses the compose `simulator` service if it is running, and restarts it at the end. It has to: it uses the same receiver, and ingest allows one owner per feed.
3. Runs `simulator run --loop --speed 1 --beep-every 5s` on the host against ingest. The simulator's output goes to `.latency/simulator.log`.
4. After a warm-up, plays the relay's `rt` Opus stream through the in-process 4G throttle. It writes these files:
   - `.latency/report.json`: every beep, the summary and the player stats;
   - `.latency/air_to_ear.prom`: the `air_to_ear_seconds` histogram in Prometheus text format.

You need Go with cgo, plus libopus (`brew install opus` or `libopus-dev`) for decoding. The simulator needs ffmpeg to encode the beeps.

| Variable | Default | Meaning |
| --- | --- | --- |
| `LATENCY_FEED` | `0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b` (SFO Tower) | Feed to beep on and play. It must be `legal_status = 'live'` (the dev seed is). |
| `LATENCY_SCENARIO` | `normal_tower` | Simulator scenario (its receiver must own the feed). |
| `LATENCY_DURATION` | `120s` | Playing time after warm-up. |
| `LATENCY_BEEP_EVERY` | `5s` | Beep interval. |
| `LATENCY_THROTTLE` | `4g` | `4g`, `none`, or an empty value to skip the proxy. |
| `LATENCY_WARMUP` | `10` | Seconds between starting the simulator and starting playback. |
| `LATENCY_INGEST_URL` | `wss://localhost:7443/v1/edge` | Ingest edge endpoint (dev PKI). |
| `RELAY_ORIGIN` | `http://localhost:8088` | Relay origin. |
| `URL_SIGNING_KEY_CURRENT` | the `.env.example` dev key | Must match the relay. The harness signs its own `rt` URL with `packages/edgekit/urlsign`. |

The run prints something like this:

```
air-to-ear latency  feed=0193b0f2-…  profile=4g  played 40s  live offset 1692 ms  stalls 0 (0 ms)
 beep     freq  air (UTC)          lag   air→ear
    0    700Hz  15:07:11.146     234ms    1.927s
    …
beeps matched 8, missed 0, unmatched onsets 0
p50 1.927s  p95 2.147s  (gate p50 < 3s, p95 < 6s)
PASS
```

- `lag` is media time minus air time. It is the relay's timeline offset: the jitter buffer plus transport.
- `live offset` is how far behind the wall clock the player started.
- In steady state, air→ear ≈ lag + live offset + stalls.

## Run it by hand

```sh
cd tools/simulator && go run . run --loop --beep-every 5s --beep-feed "SFO Tower" --beep-log /tmp/beeps.jsonl scenarios/normal_tower.yaml
cd tools/latency && go run ./cmd/latency --url 'http://localhost:8088/v1/live/<feed>/rt/<exp>.<sig>/opus.m3u8' \
    --beep-log /tmp/beeps.jsonl --duration 2m --throttle 4g --report report.json --metrics air_to_ear.prom
```

You can give the stream in either of two ways:

- **`--url`:** any `StreamGrant.url`, either the Opus media playlist or the multivariant playlist. The harness picks the Opus variant.
- **`--origin` with `--feed`:** the harness signs a URL with the key in `$URL_SIGNING_KEY_CURRENT` (change the variable name with `--signing-key-env`).

`go run ./cmd/latency -h` lists every flag.

| Flag | Default | Meaning |
| --- | --- | --- |
| `--duration` | `60s` | How long to play. |
| `--throttle` | off | `4g`: 150 ms RTT ±40 ms, 1.5 Mbps down / 0.75 Mbps up, 0.5 % of packets delayed 300 ms. `none`: proxy without shaping. |
| `--max-latency` | `20s` | Longest air-to-ear that still counts as a match. Keep it under 8 beep intervals (see matching below). |
| `--expect-within` | `6s` | A beep that aired after playback started, and at least this long before the end, must be heard. If it isn't, it counts as +Inf. |
| `--min-beeps` | `5` | Fail unless at least this many beeps match. |
| `--p50` / `--p95` | `3s` / `6s` | The gate. |
| `--start-buffer` / `--resume-buffer` | from the playlist | Startup and rebuffer thresholds. The defaults are `PART-HOLD-BACK` and `PART-TARGET`. |

**Exit codes:**

- `0`: pass.
- `1`: the gate failed (p50, p95 or too few beeps).
- `2`: an error, such as an unreachable stream, a bad flag or an unreadable beep log.

## How it measures

**Beeps** (`tools/simulator`, `--beep-every`):

- Every interval, the simulator keys a 300 ms carrier on the beep feed.
- The carrier holds a pure tone at 700 + 150·(*i* mod 8) Hz, -12 dBFS. It skips the radio chain, so the tone starts in the first frame.
- Beeps are moved off scenario transmissions so they never overlap one.
- Each beep appends a line to the beep log: `{"i","feed_id","freq_hz","air_ms","sent_wall_ms"}`.

**Player** (`internal/player`):

- Loads the media playlist and starts `PART-HOLD-BACK` behind the newest listed part, fetching the init segment and those parts in parallel.
- Follows the live edge with blocking reloads (`_HLS_msn` / `_HLS_part`). At the same time it fetches the preload-hinted part, which blocks at the origin until the part is published.
- Parses fMP4 (`internal/fmp4`) and decodes Opus with `packages/edgekit/opus`.

**Playback model** (`internal/playback`):

- Playback starts once `PART-HOLD-BACK` of media is buffered, then advances in real time.
- If the buffer runs dry, the player stalls until a part's worth is buffered again. Stalls push every later sample back.
- A missing part is played through as a gap.
- There is no catch-up.

**Detection** (`internal/goertzel`): a Goertzel filter runs over 20 ms windows of decoded audio. A beep is reported when one beep frequency holds at least 60 % of the window energy, at -30 dBFS or louder, for at least 160 ms. The ear time is the model's output time for the first window of that run.

**Matching** (`internal/beeps`):

- A heard tone matches the latest logged beep of the same frequency that aired up to `--max-latency` before the ear time.
- Frequencies repeat every 8 beeps. The harness warns when that repeat period is not longer than `--max-latency`.

**Statistics** (`internal/stats`): nearest-rank p50 and p95, where missed beeps count as +Inf, plus the `air_to_ear_seconds` histogram (buckets 0.5 s … 30 s).

**4G throttle** (`internal/throttle`): an in-process reverse proxy. Each request pays one RTT drawn from 150 ± 40 ms. Bytes cross one shared link per direction in 1460-byte packets, so concurrent requests share bandwidth. A spiked packet holds up the rest of its response. TCP handshakes and slow start are not modelled.

### Accuracy

- **Resolution is one 20 ms window.** The reported onset is 0–30 ms after the beep's first frame: up to one window, plus the Opus encoder lookahead (about 6.5 ms). This biases air→ear slightly upward, which errs on the conservative side.
- **Both clocks must be the same.** Air time comes from the simulator's clock and ear time from the harness's clock. Run both on one machine, or on NTP-synced machines. Keep the simulator at `--speed 1`.
- **Only Opus is decoded.** The AAC fallback variant is not measured.

## Tests

```sh
cd tools/latency && go test -race ./...   # needs cgo + libopus; Opus-dependent tests skip without it
```

Every package has unit tests:

- playlist and multivariant parsing;
- fMP4 demux, including an ffmpeg-muxed file when ffmpeg is present;
- Goertzel detection;
- the playback model;
- throttle shaping;
- beep-log parsing and matching;
- percentiles and the histogram.

The end-to-end tests in `cmd/latency` run the whole harness against `internal/fakeorigin`. That is an in-process LL-HLS origin shaped like the relay: blocking reloads, blocking hinted parts, Opus fMP4 with beeps at a known media offset.

- **Known delay:** with an injected 0.5 s delay the harness must measure every beep within ±250 ms of the expected value, and pass. With a 2.5 s delay every value must move by exactly 2 s, and the p50 gate must fail (exit 1).
- **4G profile:** the same run through the throttle. It is skipped with `-short`, which is what `make test` uses.

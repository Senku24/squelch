# Simulator

A fake receiver for local development and tests. It plays a scenario (synthetic ATC audio plus matching ADS-B tracks) exactly as a receiver box would, speaking the edge protocol in `contracts/edge-protocol.md` with a dev mTLS certificate. No radio hardware is needed.

Audio is our own: TTS (macOS `say`, `espeak-ng`, or a built-in synth voice) passed through an airband chain (300–3400 Hz band-pass, compression, key-up, squelch tail, pink-noise hiss), or a recording from our own receivers. Never a third-party stream or recording.

Requires `ffmpeg` with libopus. `espeak-ng` is optional; `--tts auto` uses `say` on macOS, then `espeak-ng`, then `synth`.

## Commands

```
make e2e                       # every scenario against an in-process sink, verified (WP3 acceptance)
make sim SCENARIO=go_around    # one scenario to $SQUELCH_INGEST_URL (default wss://localhost:7443/v1/edge)
make sim-sink                  # reference cloud endpoint on :7443 (stands in for ingest until WP5)
make sim-certs                 # write the dev PKI to tools/simulator/certs/

cd tools/simulator
go run . validate                          # check scenario files
go run . render --tts say                  # pre-render audio into the cache
go run . run --loop --truth truth.jsonl scenarios/normal_tower.yaml
go run . raw scenarios/normal_tower.yaml   # raw PCM + readsb JSON for the edge daemon (WP4)
```

| Command | What it does |
| --- | --- |
| `e2e` | Starts a sink per scenario, streams each scenario at `--speed` (default 10x) and verifies: no protocol violations, the full duration was reached, frame and close counts match on both sides, ADS-B batches match, every backfill upload verifies, and the scenario's `expect` block holds. `--report-dir` writes one JSON report per scenario. |
| `run` | Streams one scenario to `--target`. `--loop` repeats forever, `--speed 1` (default) is real time, `--enc json` uses the dev JSON encoding, `--truth` appends ground truth. `--beep-every` adds latency beeps (below). |
| `raw` | Edge-daemon input: feed *i* is 16 kHz s16le mono PCM on TCP `--pcm` port + *i* (silence between calls, carrier noise while stuck), and ADS-B is served as readsb `GET /data/aircraft.json` on `--adsb`. `--stdout <feed label>` writes one feed's PCM to stdout instead. |
| `sink` | The reference cloud endpoint (`packages/edgekit/sink`): `GET /v1/edge`, `PUT /upload/{id}`, `GET /report`, `POST /command` (e.g. resquelch). `--strict` (default) accepts only the dev receiver certificates. |
| `render` | Renders all audio into the cache (`SQUELCH_SIM_CACHE`, default the OS user cache dir) and prints timings. |
| `certs` | Writes the dev CA, server and receiver certificates; `--sql` prints the receiver fingerprint updates. |

The Docker image (`tools/simulator/Dockerfile`, compose services `simulator` and `simulator-sink`) uses `espeak-ng` and loops `SIM_SCENARIO` (default `normal_tower`).

## Scenarios

`scenarios/*.yaml`. The file name must equal `name`. Unknown keys are errors.

| Scenario | Length | What it exercises |
| --- | --- | --- |
| `normal_tower` | 240 s | Busy tower and ground, four aircraft |
| `handoff_approach_to_tower` | 340 s | Approach-to-tower handoff (AutoSwitch) |
| `mayday_bird_strike` | 480 s | Mayday, squawk 7700, return to land (event detection) |
| `stuck_squelch` | 240 s | Carrier stuck open at 40 s: forced close at 60 s, `stuck_squelch` health |
| `receiver_drop` | 300 s | Link down for 120 s: ring buffer, reconnect, backfill upload |
| `go_around` | 240 s | Go-around and re-sequence |
| `ambiguous_callsigns` | 180 s | UAL574 and UAL547 on one frequency (attribution must abstain when unsure) |

```yaml
name: example
description: One line.
duration_s: 120
receiver: ksfo-sim-01          # site in devpki.Receivers and db/seed/dev.sql
airport: KSFO
feeds:                         # ids match db/seed/dev.sql
  - { id: 0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b, label: SFO Tower, frequency_khz: 120500 }
transmissions:
  # TTS: text is spoken by an abstract voice (atc1, atc2, pilot1..pilot4)
  - { at: 2, feed: SFO Tower, speaker: atc, callsign: UAL574, voice: atc1, text: "United five seventy four, cleared to land." }
  # Recording (relative to this file); text is optional transcript truth; audio_raw skips the radio chain
  - { at: 9, feed: SFO Tower, speaker: pilot, callsign: UAL574, audio: rec/ual574.wav, text: "Cleared to land, United five seventy four." }
  # Test tone (latency harness)
  - { at: 30, feed: SFO Tower, speaker: atc, tone_hz: 1000, tone_s: 0.5 }
aircraft:
  - icao24: a4c2f1
    callsign: UAL574
    type_code: B738
    category: A3
    track:                     # waypoints, interpolated at 1 Hz
      - { t: 0,   lat: 37.60, lon: -122.33, alt_ft: 1500, gs_kt: 140, squawk: "4521" }
      - { t: 120, lat: 37.62, lon: -122.38, alt_ft: 13,   gs_kt: 10,  on_ground: true }
faults:
  - { at: 40, kind: stuck_carrier, feed: SFO Tower, duration_s: 120 }
  - { at: 90, kind: drop, duration_s: 30 }
expect:                        # checked by e2e
  sessions: 2
  forced_resquelch: 1
  stuck_reported: true
  min_backfills: 1
  aircraft: 1
  squawks: ["4521"]
  min_transmissions: 2
```

Rules the loader enforces: pilot calls name the talking aircraft (`callsign`, ground truth) and it must have a track; calls on one feed that overlap are shifted later with a warning (a 600 ms gap); no call is placed on a feed while its carrier is stuck; frequencies are in the airband.

## Latency beeps (WP5)

`run --beep-every 5s [--beep-feed "SFO Tower"] [--beep-log beeps.jsonl]` adds, on top of the scenario, a short carrier on one feed (`--beep-feed` takes a feed id or label; default: the first feed) every interval: `carrier_open`, about 300 ms of a pure tone, `carrier_close`. `tools/latency` detects the tones at a headless LL-HLS player and measures air-to-ear latency (`contracts/relay.md` §5).

- Beep *i* (counted from 0 across loops) is a sine at 700 + 150·(*i* mod 8) Hz, -12 dBFS, 5 ms ramps, without the radio chain, so the tone starts in the first frame. It is Opus-encoded like every other clip (ffmpeg libopus, 16 kHz mono, 24 kbps, 20 ms) and cached.
- Beeps never overlap scenario carriers on that feed: a beep is delayed until the frequency has been clear for 300 ms, and skipped if that pushes it past the next slot or the end of the loop.
- Each beep whose first frame goes out live appends a line to the beep log (beeps captured during an uplink drop are not logged):

```json
{"i":3,"feed_id":"0193b0f2-…","freq_hz":1150,"air_ms":1765360005000,"sent_wall_ms":1765360005001}
```

`air_ms` is the `start_ts_ms` of the beep's first audio frame. Keep `--speed 1`: at other speeds edge timestamps are scenario time, not wall time.

## Ground truth

`run --truth file.jsonl` appends one line per transmission:

```json
{"tx":3,"feed_id":"…","feed_label":"SFO Tower","start_ms":1765360000000,"end_ms":1765360003100,"speaker_role":"pilot","callsign":"UAL574","icao24":"a4c2f1","text":"Cleared to land, United five seventy four."}
```

Use it to score ASR word error rate and attribution precision (WP6) against what was really said and who said it.

## Dev PKI

`packages/edgekit/devpki` derives the CA, server and receiver keys (Ed25519) from fixed seeds, so fingerprints are stable and match `db/seed/dev.sql`. **Dev only.** Production ingest must trust only the production CA and must never load these certificates. The server certificate covers `localhost`, `ingest`, `sink` and `simulator-sink`.

macOS's system `curl` (LibreSSL) cannot negotiate Ed25519 certificates; use a Homebrew curl or a Go client to call the sink's `/report` over HTTPS.

# Implementation plan

This is the build plan for Squelch. It is written for an AI coding agent: work packages (WP) run in order, each lists what to build, the files it touches and the checks that accept it. There are no dates or estimates. Do not start a WP until the previous one passes its acceptance checks.

Interfaces are defined in `contracts/` and the schema in `db/schema.sql`. If a WP needs an interface change, change the contract first, regenerate types (`make contracts`), then implement.

## System at a glance

```mermaid
flowchart LR
  SIM["tools/simulator (dev) or real receiver"] -->|edge protocol, mTLS| EDGE[services/edge]
  EDGE --> ING[services/ingest]
  EDGE --> FUS[services/fusion]
  ADSBLOL[adsb.lol API] --> FUS
  ING -->|audio| S3[(object store)]
  ING -->|transmissions.closed| RP[(Redpanda)]
  ING --> REL[services/relay LL-HLS]
  REL --> CDN[CDN] --> APPS[iOS / Android]
  RP --> ASR[services/asr] -->|transcripts, attributions| RP
  FUS -->|positions.fused| RP
  RP --> EVT[services/asr event worker] -->|events.*| RP
  RP --> API[services/api REST+WS] --> APPS
  RP --> NOT[services/notifier] --> APNS[APNs/FCM]
  RC[RevenueCat] -->|webhook| API
  API --> PG[(Postgres+Timescale)]
  API --> RD[(Redis)]
```

## Global conventions

- **IDs:** UUIDv7 for rows, except `transmission.id` = first 16 bytes of SHA-256(`feed_id || start_ts_ms`) as hex.
- **Time:** all timestamps UTC, `timestamptz`, milliseconds in JSON as ISO-8601.
- **Errors:** RFC 7807 problem+json with `type`, `title`, `status`, `code`. Codes are listed in `contracts/openapi.yaml`.
- **Config:** 12-factor env vars; every service ships `.env.example`.
- **Logging:** JSON with `trace_id`, `feed_id`, `transmission_id`, `user_hash`, `component`, `latency_ms`.
- **Metrics:** Prometheus on `:9090/metrics` per service; names in `docs/BACKEND.md`.
- **Feature flags:** a `flags` table read by the API and pushed to clients in `/v1/config` (kill switches, paywall copy, market editions).
- **Accessibility:** every interactive element has a label; Dynamic Type/font scale up to XXL; reduced motion disables halos, typing and pop animations.

---

## WP0: Repository, tooling and local stack

Build:
- Monorepo layout from `CLAUDE.md`. Root `Makefile` with `dev`, `test`, `e2e`, `lint`, `contracts`, `migrate`.
- `infra/docker-compose.yml`: postgres:16 with timescaledb, redis:7, redpanda, minio, mailhog (optional), all services, simulator.
- CI (GitHub Actions): lint + unit tests per language, contract generation check, migration check.
- `docs/DECISIONS.md` started.

Accept when:
- `make dev` brings up the stack with healthy containers on a clean machine.
- `make lint test` passes on the empty skeleton.

## WP1: Contracts and code generation

Build:
- `packages/contracts`: generate Go server stubs and clients from `contracts/openapi.yaml` (oapi-codegen), TypeScript types (openapi-typescript), Swift (swift-openapi-generator), Kotlin (openapi-generator).
- JSON Schemas for WebSocket and topic payloads from `contracts/websocket.md` and `contracts/events.md`, with generated types.

Accept when:
- `make contracts` regenerates without diff in CI.
- A contract test validates sample payloads in `contracts/examples/` against the schemas.

## WP2: Database

Build:
- `db/migrations/0001_init.sql` from `db/schema.sql` (golang-migrate format).
- Seed script `db/seed/dev.sql`: 5 US airports (KSFO, KJFK, KORD, KDFW, KATL), 1 Canadian (CYYZ, `pending_legal`), UK (EGLL) and India (VABB, VIDP) airports with **no** feeds, sample feeds, one admin user.

Accept when:
- Inserting a feed with `market in ('UK','IN')` fails with the check constraint.
- Updating a closed transmission fails via the immutability trigger.
- Event status cannot move backwards (trigger test).

## WP3: Simulator

Build `tools/simulator` (Go):
- Replays recorded audio files plus a matching ADS-B track file as if it were a receiver, speaking the edge protocol (`contracts/edge-protocol.md`) with a dev mTLS cert.
- Scenario files (YAML): `normal_tower.yaml`, `handoff_approach_to_tower.yaml`, `mayday_bird_strike.yaml`, `stuck_squelch.yaml`, `receiver_drop.yaml`, `go_around.yaml`.
- Generate synthetic ATC audio with a TTS engine for test scenarios (no copyrighted or third-party recordings).

Accept when:
- Each scenario streams for its full length and can be started from `make e2e`.

## WP4: Edge daemon

Build `services/edge` (Go), per `contracts/edge-protocol.md`:
- Input: RTL-SDR/Airspy via `rtl_fm`/SoapySDR pipe per frequency (one process per channel), plus readsb/dump1090 Beast or JSON for ADS-B.
- Squelch with hysteresis, carrier open/close events, Opus 16 kHz mono 24 kbps, 20 ms frames.
- mTLS WebSocket to ingest; reconnect with jittered backoff; health frame every 5 s (SNR, squelch duty, temperature, clock offset).
- 72 h on-disk ring buffer of Opus frames with an index; serves backfill ranges by uploading to presigned URLs.
- systemd unit and watchdog; config file per site.

Accept when:
- Against the simulator's raw input mode, carrier events and Opus frames reach ingest.
- Killing the network for 2 minutes then restoring produces a backfill upload of exactly the missing ranges.
- Stuck carrier over 60 s triggers a forced re-squelch and a health flag.

## WP5: Ingest and live relay

Build `services/ingest` and `services/relay`:
- Terminate edge streams; authenticate receiver by cert fingerprint; one ingest owner per feed via Redis lease.
- VAD segmentation into transmissions (carrier events + energy VAD); write Opus/OGG to object storage at `audio/{feed}/{yyyy}/{mm}/{dd}/{transmission_id}.ogg`; insert `transmission` row after upload; publish `transmissions.closed`.
- Feed the packager in real time: LL-HLS with 400 ms parts, 2 s segments, two renditions per feed: `rt` (real-time) and `d60` (60 s delayed). AAC-LC fallback rendition for players that fail Opus-in-fMP4.
- Signed URL scheme (HMAC, 5-minute expiry, path includes rendition) validated at origin; CDN origin shield.
- Feed health: mark `offline` after 20 s without audio or health, `degraded` on squelch duty over 80% for 60 s; publish `feed.health`.
- Latency harness: inject a timestamped beep in the simulator, measure at a headless player, export `air_to_ear_seconds` histogram.

Accept when:
- p50 air-to-ear under 3 s and p95 under 6 s on the local stack with a throttled 4G profile.
- Backfilled audio is stored with `source='backfill'` and never appears in the live playlist.
- `feed_status` turns offline within 60 s of stopping the simulator.

## WP6: API core, sessions and entitlements

Build `services/api`:
- `POST /v1/session` (device-first anonymous users, optional Sign in with Apple/Google), JWT 15 min + refresh token; claims `tier`, `home_feed_id`, `market`, `edition`.
- `GET /v1/config` (flags, edition, paywall copy, prices come from RevenueCat offerings on device).
- `GET /v1/feeds`, `GET /v1/feeds/{id}`, `GET /v1/feeds/{id}/stream` (returns `rt` or `d60` signed URL by tier; home feed is `rt` for free users).
- RevenueCat webhook `POST /v1/webhooks/revenuecat`: store raw event in `store_event` (idempotent on event id), update `entitlement` with optimistic `last_event_at`; publish `entitlement.changes`; daily reconcile cron against the RevenueCat REST API.
- Free-tier quota: 3 replays/day via atomic upsert on `usage_counter`.
- Market and edition resolution from App Store / Play storefront (sent by the app) plus IP country; edition affects UI only.
- Rate limiting (Redis), RFC 7807 errors, OpenTelemetry.

Accept when:
- Acceptance scenarios A1–A6 (sessions, tiers, quotas, entitlement webhooks out of order) pass.
- A free token never receives an `rt` URL except for its home feed.

## WP7: ADS-B fusion and positions

Build `services/fusion`:
- Consume own-receiver ADS-B (`positions.raw`) and poll adsb.lol (with API key, respecting limits) for configured bounding boxes; circuit breaker on errors.
- Dedupe by icao24 and time, smooth with a constant-velocity Kalman filter, derive phase of flight (ground, takeoff, climb, cruise, descent, approach, landing).
- Drop aircraft on the block list before storage; nightly refresh of `blocked_aircraft`.
- Write `aircraft_position` hypertable (1 Hz per aircraft), publish `positions.fused`.
- API: WebSocket `positions` messages by bbox at 1 Hz (delayed 60 s for free tier); `GET /v1/aircraft/{id}`.

Accept when:
- A blocked icao24 in simulator data never appears in the DB, WebSocket or search.
- adsb.lol outage (simulated 500s) keeps own-receiver coverage flowing.

## WP8: ASR, parsing and attribution

Build `services/asr` (Python):
- Consume `transmissions.closed`; streaming model for first captions (partial words over WebSocket via `caption` with `final=false`), larger model for the final transcript; upsert `transcript (transmission_id, model_version)`.
- Aviation text normalisation: numbers, callsigns (spoken airline telephony to ICAO, e.g. "United twenty-two zero nine" to UAL2209), runways, headings, altitudes, frequencies. Telephony table in `data/`.
- Speaker role per `docs/BUSINESS_LOGIC.md` §1; controller voice embedding cache per feed per shift.
- Attribution per §1: candidates from positions near the facility at the transmission time; score; threshold + margin; write `attribution` (nullable icao24); publish `attributions`; API pushes `highlight`.
- Fine-tuning pipeline stub with a labelling export (CSV of clips + transcripts for human correction).

Accept when:
- On the simulator TTS scenarios, word error rate under 10% and callsign extraction recall over 95%.
- Ambiguous scenario (two aircraft with similar callsigns) yields `icao24 = null` and no highlight.
- Caption p95 latency under 1.5 s after transmission end on the local GPU or CPU fallback profile.

## WP9: Replay, clips and retention

Build:
- `GET /v1/feeds/{id}/history?from&to` with tier windows (free: last 24 h within 3 replays/day; premium monthly: 24 h; annual: 30 days); returns transmissions, transcripts, attributions and signed audio URLs; positions for the window via `GET /v1/positions?bbox&from&to`.
- `POST /v1/clips` with `Idempotency-Key`, max 5 minutes, renders audio clip and optional captioned MP4 (ffmpeg worker) for social sharing; `GET /v1/clips/{slug}` and `apps/web-share` page with app deep link.
- Retention cron: delete audio past 30 days, clips past expiry, downsample positions past 30 days, orphan object cleanup.

Accept when:
- Scrubbing replay returns transcript and positions aligned to within 250 ms.
- Requests beyond a tier window return 402 with `code=tier_window`.

## WP10: Events, review queue and push

Build:
- Event worker per `docs/BUSINESS_LOGIC.md` §3: rules on transcripts and positions produce candidates; LLM classifier confirms and writes title and one-line summary; dedupe key; forward-only status; high severity requires reviewer before publish; outbox to `events.confirmed`.
- Admin endpoints and a minimal admin web page (`apps/web-share/admin`, SSO-protected): review queue, approve/reject, feed kill switch, flag editor.
- Notifier: subscriptions match, per-user daily cap (default 5), quiet hours, ledger-first send to APNs/FCM.
- Home feed ranking `GET /v1/feed/home` per §4; view counts.

Accept when:
- `mayday_bird_strike.yaml` produces exactly one published event, one push per subscribed user, and a home feed card at the top.
- Replaying the same transcripts produces no duplicate events or pushes.

## WP11: Follow and AutoSwitch

Build:
- Facility map data: airport surface polygons, tower radius, TRACON/approach polygons, ARTCC sectors with altitude bands, and each facility's frequencies (from FAA NASR / Nav Canada data, see `data/README.md`).
- `GET /v1/aircraft/{id}/follow` returns current controlling feed, confidence and predicted next feed; WebSocket `follow` message on change.
- Logic per `docs/BUSINESS_LOGIC.md` §2, including parsed "contact X on Y" handoffs and the coverage-gap state.

Accept when:
- `handoff_approach_to_tower.yaml` switches the followed aircraft from Approach to Tower within 2 s of the handoff instruction, never mid-transmission.
- A sector with no carried frequency returns `state=gap` with the next covered facility and ETA.

## WP12: Search, airport requests, Learn ATC content

Build:
- `GET /v1/search` across airports (IATA/ICAO/city), ARTCCs, callsigns, flight numbers (via callsign mapping), tail numbers; blocked tails excluded; Postgres trigram indexes.
- `POST /v1/airport-requests` one vote per user; `GET` counts.
- Learn ATC: lessons in `content/lessons/*.yaml` (see format there), TTS build script producing per-line audio in each market's phraseology and accent profile; `GET /v1/lessons`, progress stored per user.

Accept when:
- Search for "UA 574", "UAL574", "N37513" and "SFO" each returns the expected first result.
- A lesson plays line by line with balloons in the app.

## WP13: iOS app

Build `apps/ios` to `docs/SCREENS.md` and `docs/DESIGN_SYSTEM.md`:
- Design tokens from `design/tokens.json` into a Swift `Theme`; Bangers + Inter bundled fonts (OFL licences included).
- Screens: Onboarding, Home feed, Live player, Follow, Replay, Search, Paywall, Logbook, Settings, Airport request, Learn ATC (lesson player), UK/India edition home.
- Map: MapLibre with a custom night style (`design/map-style.md`), aircraft layer with interpolation at 60 fps, halo rings, trails, tags; speech balloons anchored to aircraft/tower screen positions and kept on-screen.
- Audio: AVPlayer LL-HLS, background audio with lock-screen controls, setting "Stop audio when I leave the app", never auto-play on CarPlay/Bluetooth car unless started there.
- Purchases: RevenueCat SDK, paywall per `docs/SCREENS.md` §Paywall, restore, trial reminder local notification at day 5 in addition to server push.
- Live Activity and lock-screen widget for the followed flight; home-screen widget for pinned airports.
- Deep links: `squelch://feed/{id}`, `squelch://event/{id}`, `squelch://clip/{slug}`, universal links via web-share.
- Rolling digits for every changing number (speed, altitude, counts, timers).

Accept when:
- UI snapshot tests for every screen in every state listed in `docs/SCREENS.md`, light content on dark base, Dynamic Type XXL, reduced motion.
- Acceptance scenarios B1–B12 pass in XCUITest against the local stack.

## WP14: Android app

Same scope as WP13 with Compose, Media3 ExoPlayer, RevenueCat Android, FCM, Glance widgets, ongoing notification for the followed flight.

Accept when:
- Screenshot tests (Paparazzi) for every screen state; B1–B12 pass in Espresso/Compose UI tests.

## WP15: Hardening and launch readiness

Build:
- Load test: 100x listener spike on one feed via CDN logs replay; WebSocket fan-out to 50k connections; shed captions and positions before audio.
- Kill switch drill: disabling a feed stops new URLs immediately and playback within 60 s.
- Privacy: account deletion endpoint and flow; data export; blocked aircraft audit.
- App Store and Play review notes, privacy labels, subscription disclosures (Guideline 3.1.2), age rating 12+ (infrequent profanity in real radio).
- SLO dashboards and alerts from `docs/BACKEND.md`.

Accept when:
- All scenarios in `docs/ACCEPTANCE.md` pass.
- SLO alerts fire in a chaos test (receiver drop, ASR lag, Redpanda down while audio continues).

---

## Environment variables (minimum)

| Variable | Used by | Purpose |
| --- | --- | --- |
| `DATABASE_URL` | api, ingest, fusion, asr, notifier | Postgres |
| `REDIS_URL` | api, ingest | leases, rate limits, fan-out |
| `KAFKA_BROKERS` | all services | Redpanda |
| `S3_ENDPOINT`, `S3_BUCKET`, `S3_ACCESS_KEY`, `S3_SECRET_KEY` | ingest, api, asr | audio and clips |
| `URL_SIGNING_KEY_CURRENT`, `URL_SIGNING_KEY_PREVIOUS` | api, relay | signed stream and clip URLs |
| `JWT_SIGNING_KEY` | api | session tokens |
| `REVENUECAT_WEBHOOK_SECRET`, `REVENUECAT_API_KEY` | api | entitlements |
| `ADSBLOL_API_KEY` | fusion | adsb.lol access |
| `APNS_KEY_ID`, `APNS_TEAM_ID`, `APNS_KEY`, `FCM_SERVICE_ACCOUNT` | notifier | push |
| `LLM_API_KEY`, `LLM_MODEL` | asr (event classifier) | event confirmation and summaries |
| `ASR_MODEL_STREAMING`, `ASR_MODEL_FINAL` | asr | model paths |
| `EDGE_CA_CERT`, `EDGE_CA_KEY` | api (provisioning), ingest | receiver mTLS |

## Test strategy

| Layer | Tooling | Must cover |
| --- | --- | --- |
| Unit | go test, pytest, XCTest, JUnit | parsers, scoring, ranking, quota, state machines |
| Contract | schema validation on examples | every REST, WS and topic payload |
| Integration | Docker Compose + testcontainers | webhooks, idempotence, outbox, retention |
| End to end | simulator scenarios + API client | `docs/ACCEPTANCE.md` A and C scenarios |
| UI | snapshot + UI tests | `docs/ACCEPTANCE.md` B scenarios, all screen states |
| Performance | k6, custom latency harness | air-to-ear, WS fan-out, spike |

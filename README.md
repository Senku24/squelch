# Squelch

Live air traffic control radio, made readable. Squelch streams airband audio from its own receivers, captions every call in a speech balloon on a night airport map, highlights the aircraft that is talking, follows a flight across frequencies, replays the last 30 days and alerts on mayday-class events. The app is free to use; Premium removes the 60-second delay.

> "Squelch" is a working name kept in one `APP_NAME` constant. Markets: USA, Canada, UK, India. Live local audio exists only for US and Canadian feeds (Canada ships `pending_legal`).

![Squelch screens](docs/screenshots/overview.png)

## Screens

These are the approved designs that the iOS and Android apps implement (WP13–14). Every state is specified in [docs/SCREENS.md](docs/SCREENS.md).

| | | |
| :---: | :---: | :---: |
| <img src="docs/screenshots/onboarding.png" width="220" alt="Onboarding"><br>**Onboarding**: three steps, then "Start listening free" | <img src="docs/screenshots/home-map.png" width="220" alt="Home"><br>**Home**: pinned airports, "Happening now", mini-player | <img src="docs/screenshots/player.png" width="220" alt="Player"><br>**Player**: night map, speech balloons, talking aircraft highlighted |
| <img src="docs/screenshots/follow.png" width="220" alt="Follow"><br>**Follow a flight**: AutoSwitch changes channel with the handoff | <img src="docs/screenshots/replay.png" width="220" alt="Replay"><br>**Replay**: synced scrub timeline, ±15 s, back to live | <img src="docs/screenshots/search.png" width="220" alt="Search"><br>**Search**: flights, airports and centers |
| <img src="docs/screenshots/logbook.png" width="220" alt="Logbook"><br>**Logbook**: listening stats and stamps | <img src="docs/screenshots/paywall.png" width="220" alt="Paywall"><br>**Paywall**: close button, prices first, today / day 5 / day 7 trial timeline | <img src="docs/screenshots/india-edition.png" width="220" alt="India edition"><br>**UK / India edition**: no local audio; traffic, events and Learn ATC |

## Architecture

```
 receiver box                         cloud (one region + CDN)
┌──────────────┐  mTLS WebSocket  ┌────────┐ live records ┌───────┐ LL-HLS ┌─────┐
│ SDR → squelch│ ───────────────▶ │ ingest │ ───────────▶ │ relay │ ─────▶ │ CDN │ ─▶ apps
│ → Opus, ring │ ◀─ acks/backfill │        │  (lease)     └───────┘        └─────┘
│ buffer, ADS-B│                  └───┬────┘
└──────────────┘                      │ S3 (Ogg Opus) · Postgres/Timescale · Redpanda
                                      ▼
            asr + attribution + events (Python) · fusion (ADS-B) · api + WS gateway · notifier
```

- **Audio never waits on AI.** The relay reads live frames straight from the ingest instance that owns the feed; captions and highlights can degrade, audio cannot.
- **Never a wrong highlight.** Attribution abstains when unsure.
- **Own receivers only.** No third-party audio streams; ADS-B from our receivers and adsb.lol (ODbL).
- **Privacy first.** FAA LADD and owner-blocked aircraft are dropped before storage.

Interfaces live in [contracts/](contracts/): REST ([openapi.yaml](contracts/openapi.yaml)), [WebSocket](contracts/websocket.md), [edge protocol](contracts/edge-protocol.md), [relay](contracts/relay.md) and [topics](contracts/events.md).

## Stack

| Area | Choice |
| --- | --- |
| Apps | SwiftUI (iOS 17+) and Jetpack Compose, MapLibre, AVPlayer / Media3 for LL-HLS |
| Edge, ingest, relay, fusion, API | Go 1.27 (chi, coder/websocket, pgx, franz-go, libopus via cgo) |
| ASR, attribution, events | Python 3.14, faster-whisper |
| Data | Postgres 18 + TimescaleDB 2.32, Redis 8, S3 (MinIO locally), Redpanda 26 |
| Billing / push | RevenueCat; APNs + FCM |
| Tooling | pnpm 12 + Turborepo, TypeScript 7, Docker Compose, GitHub Actions |

## Quick start

Requirements: Docker, Go 1.27, Node 26 + pnpm, Python 3.14, `ffmpeg` and `libopus` (`brew install ffmpeg opus` / `apt install ffmpeg libopus-dev`). iOS: Xcode + XcodeGen. Android: JDK 25 + Gradle.

```sh
cp .env.example .env
make dev        # infra → migrations → seed, facilities, lessons → every service and a looping simulated receiver
make test       # unit tests, all languages
make e2e        # simulator scenarios + edge daemon end to end
make e2e-stack  # ingest, fusion and API acceptance against real Postgres/Redis/Redpanda/MinIO
make latency    # air-to-ear through ingest → relay → player on a 4G profile (needs make dev)
make lint
make obs-up     # Prometheus :9090, Alertmanager :9093, Grafana :3000
make loadtest drill-killswitch drill-legal chaos   # WP15 hardening tools
```

With `make dev` running, the simulator streams KSFO into ingest and the relay serves it on `:8088`. Get a session and a signed stream URL from the API on `:8080`:

```sh
TOKEN=$(curl -s localhost:8080/v1/session -d '{"device_id":"dev-device-0001","storefront":"USA","platform":"ios","app_version":"1.0.0"}' | jq -r .access_token)
curl -s -H "Authorization: Bearer $TOKEN" localhost:8080/v1/feeds/0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b/stream   # free: d60 URL
curl -s -H "Authorization: Bearer $TOKEN" "localhost:8080/v1/search?q=UAL574"                                     # fused ADS-B
```

Live positions arrive over `ws://localhost:8080/v1/ws?token=$TOKEN`: send `{"type":"subscribe","channel":"bbox","bbox":[-123,37.2,-121.8,38]}` and receive a `positions` message every second (60 s behind for free users away from their home airport).

The web share page and admin console run on `:3100` (`/c/{slug}`, `/e/{id}`, `/admin`).

Metrics (`/metrics`): ingest `:9111`, relay `:9112`, API `:9113`, fusion `:9114`, ASR `:9115`, events `:9116`, notifier `:9117`, clip worker `:9118`. No radio hardware is needed anywhere: [tools/simulator](tools/simulator) replays scenarios (normal tower, handoff, go-around, mayday, receiver drop, stuck squelch) as a real receiver would.

## Repository

| Path | What |
| --- | --- |
| `apps/ios`, `apps/android`, `apps/web-share` | Mobile apps and the shared-clip page |
| `services/edge` | Receiver daemon: SDR input, squelch, Opus, 72 h ring buffer, backfill |
| `services/ingest` | Edge sessions, feed leases, storage, backfill, feed health ([README](services/ingest/README.md)) |
| `services/relay` | LL-HLS packager and origin, signed URLs, 60 s delayed rendition ([README](services/relay/README.md)) |
| `services/api` | REST + WebSocket gateway, sessions, entitlements, positions ([README](services/api/README.md)) |
| `services/fusion` | ADS-B fusion: own receivers + adsb.lol, Kalman smoothing, phase of flight, block list ([README](services/fusion/README.md)) |
| `services/asr` | Whisper ASR, aviation normaliser, speaker role, attribution, event worker, lesson TTS build ([README](services/asr/README.md)) |
| `services/notifier` | Push fan-out with caps and quiet hours, APNs/FCM sender, day-5 trial reminder ([README](services/notifier/README.md)) |
| `packages/contracts`, `packages/edgekit` | Generated types (Go, TS, Swift, Kotlin); shared edge protocol, Ogg Opus, dev PKI |
| `db/` | Migrations, dev seed |
| `tools/simulator`, `tools/latency` | Fake receiver; air-to-ear latency harness |
| `tools/loadtest`, `tools/drills`, `tools/chaos` | CDN spike and 50k WebSocket load, kill-switch and legal drills, failure injection |
| `infra/` | Docker Compose, Terraform (AWS + Timescale Cloud), Prometheus rules, alerts, Grafana dashboards |
| `docs/runbooks`, `docs/store` | Operations runbooks; App Store / Play privacy labels, disclosures, review notes |
| `docs/`, `design/` | PRD, backend, business logic, design system, screens, acceptance, decisions |

## Status

| Work package | State |
| --- | --- |
| WP0–WP2 Repo, contracts, database | Done |
| WP3 Simulator | Done |
| WP4 Edge daemon | Done |
| WP5 Ingest and live relay | Done: air-to-ear p50 1.9 s on a simulated 4G link |
| WP6 API, sessions and entitlements | Done: tiered stream grants, replay quotas, RevenueCat webhooks + reconcile |
| WP7 ADS-B fusion and positions | Done: 1 Hz Kalman-smoothed tracks, phase of flight, LADD/owner block list end to end, adsb.lol circuit breaker, positions WebSocket |
| WP8 ASR and attribution | Done: streaming + final Whisper passes, aviation normaliser, abstaining attribution, captions and highlights over WebSocket |
| WP9 Replay, clips, retention | Done: positions replay, captioned clip renderer, public share pages, retention cron |
| WP10 Events and push | Done: rules + LLM confirmation, reviewer queue and admin console, kill switch, notifier with caps and quiet hours, ranked home feed |
| WP11 Follow and AutoSwitch | Done: facility geometry, hysteresis + parsed handoffs, gap / landed / lost states |
| WP12 Search, requests, Learn ATC | Done: trigram search (UA 574 → UAL574), airport requests, lessons with TTS build, logbook and stamps |
| WP13 iOS | Done: SwiftUI app, MapLibre night map, balloons, LL-HLS player, RevenueCat paywall, widget + Live Activity |
| WP14 Android | Code complete: Compose app, Media3, RevenueCat, FCM, Glance widget (needs a Gradle build and run; not compiled in this environment) |
| WP15 Hardening | Done: load and fan-out tools, kill-switch drill, account deletion and export, SLO dashboards and alerts, chaos scripts, store docs |

Progress is tracked in [TASKS.md](TASKS.md); every deviation from the docs is logged in [docs/DECISIONS.md](docs/DECISIONS.md).

## Legal

Live audio comes only from Squelch-operated receivers, for US and (after legal review) Canadian facilities. The schema forbids UK and Indian audio feeds. Aircraft data © adsb.lol contributors, [ODbL](https://opendatacommons.org/licenses/odbl/). Market rules in [docs/MARKETS_AND_LEGAL.md](docs/MARKETS_AND_LEGAL.md) come from research, not counsel; each market needs telecom-law review before launch.

## License

Proprietary. All rights reserved.

# Squelch

**Live air traffic control radio, made readable.**

Squelch streams airband audio from its own receivers. It captions every transmission as a speech balloon on a night airport map and highlights the aircraft that is talking. It can follow a flight across frequencies, replay the last 30 days and alert on mayday-class events. The app is free to use; Premium removes the 60-second delay.

[![CI](https://github.com/Senku24/squelch/actions/workflows/ci.yml/badge.svg)](https://github.com/Senku24/squelch/actions/workflows/ci.yml)

![Squelch screens](docs/screenshots/overview.png)

> "Squelch" is a working name, kept in a single `APP_NAME` constant. Markets: USA, Canada, UK and India. Live local audio is limited to US and Canadian facilities.

## Features

- **Live audio:** low-latency HLS (LL-HLS), about 2 s air-to-ear, from Squelch-operated receivers only.
- **Captions:** Whisper transcription with aviation-aware normalisation, shown as speech balloons.
- **Talker highlight:** callsign and ADS-B attribution. When unsure, no aircraft is highlighted.
- **Follow a flight:** AutoSwitch changes channel as the flight is handed off.
- **Replay and clips:** a 30-day synced timeline and captioned share clips.
- **Incident alerts:** rule detection plus LLM confirmation and human review, with push caps and quiet hours.
- **Learn ATC:** lessons, a logbook and stamps.
- **Fair paywall:** always closable, prices shown first, transparent trial timeline, no weekly plan.

## Screens

| | | |
| :---: | :---: | :---: |
| <img src="docs/screenshots/home-map.png" width="220" alt="Home screen"><br>**Home** | <img src="docs/screenshots/player.png" width="220" alt="Player screen"><br>**Player** | <img src="docs/screenshots/follow.png" width="220" alt="Follow a flight screen"><br>**Follow a flight** |
| <img src="docs/screenshots/replay.png" width="220" alt="Replay screen"><br>**Replay** | <img src="docs/screenshots/logbook.png" width="220" alt="Logbook screen"><br>**Logbook** | <img src="docs/screenshots/paywall.png" width="220" alt="Paywall screen"><br>**Paywall** |

Full specs for every screen and state are in [docs/SCREENS.md](docs/SCREENS.md) and [design/](design/).

## Architecture

```
 receiver box                        cloud (one region + CDN)
┌──────────────┐  mTLS WebSocket  ┌────────┐  live frames  ┌───────┐ LL-HLS ┌─────┐
│ SDR → squelch│ ───────────────▶ │ ingest │ ────────────▶ │ relay │ ─────▶ │ CDN │ ─▶ apps
│ → Opus, ring │ ◀─ acks/backfill └───┬────┘               └───────┘        └─────┘
│ buffer, ADS-B│                      │  S3 · Postgres/Timescale · Redpanda
└──────────────┘                      ▼
        asr · attribution · events (Python)  ·  fusion  ·  api + WebSocket  ·  notifier  ·  clip worker
```

Design principles:

- **Audio never waits on AI.** The relay reads live frames directly from ingest. Captions and highlights can degrade; audio cannot.
- **Never a wrong highlight.** Attribution abstains when confidence is low.
- **Privacy first.** FAA LADD and owner-blocked aircraft are dropped before storage. Deletion and export are supported under PIPEDA, UK GDPR and DPDP.

Interfaces are contract-first in [contracts/](contracts/): [REST](contracts/openapi.yaml), [WebSocket](contracts/websocket.md), [edge protocol](contracts/edge-protocol.md) and [event topics](contracts/events.md). `make contracts` regenerates the Go, TypeScript, Swift and Kotlin types.

## Stack

| Layer | Technology |
| --- | --- |
| Mobile | SwiftUI (iOS 17+), Jetpack Compose, MapLibre, AVPlayer / Media3 |
| Services | Go 1.27: chi, coder/websocket, pgx, franz-go |
| AI | Python 3.14, faster-whisper |
| Data | Postgres 18 + TimescaleDB, Redis 8, S3 (MinIO locally), Redpanda |
| Web | Next.js, TypeScript, pnpm + Turborepo |
| Platform | Docker Compose, Terraform, Prometheus, Grafana, RevenueCat, APNs/FCM |

## Getting started

**Requirements:**
- Docker, Go 1.27, Node 26 with pnpm, and Python 3.14.
- `ffmpeg` and `libopus`: `brew install ffmpeg opus`.
- Optional: Xcode with XcodeGen for iOS, and JDK 25 with Gradle for Android.

```sh
cp .env.example .env
make dev          # infra, migrations, seed data, all services and a simulated receiver
```

A full manual walkthrough of every feature is in [docs/LOCAL_TESTING.md](docs/LOCAL_TESTING.md).

No radio hardware is needed. [tools/simulator](tools/simulator) replays recorded scenarios as a real receiver would: tower traffic, handoffs, a go-around, a mayday, a receiver drop and a stuck squelch.

| Command | Purpose |
| --- | --- |
| `make test` | Unit tests across all languages |
| `make lint` | golangci-lint, ruff, eslint, swiftlint, ktlint |
| `make e2e` | Simulator acceptance scenarios |
| `make e2e-stack` | Integration tests against real Postgres, Redpanda and MinIO |
| `make latency` | Air-to-ear latency on a simulated 4G link |
| `make obs-up` | Prometheus `:9090`, Alertmanager `:9093`, Grafana `:3000` |
| `make loadtest` · `make chaos` · `make drill-killswitch` | Load, failure and drill tooling |

### Local endpoints

| Service | Address |
| --- | --- |
| API (REST + WebSocket) | `http://localhost:8080` |
| Relay (LL-HLS) | `http://localhost:8088` |
| Web share and admin | `http://localhost:3100` |

Metrics are served at `/metrics` on these ports:

| Service | Port |
| --- | --- |
| ingest | `9111` |
| relay | `9112` |
| API | `9113` |
| fusion | `9114` |
| ASR | `9115` |
| events | `9116` |
| notifier | `9117` |
| clip worker | `9118` |

## Repository

| Path | Contents |
| --- | --- |
| `apps/` | iOS, Android and the Next.js share page and admin console |
| `services/` | edge, ingest, relay, fusion, api, asr, notifier |
| `packages/` | Generated contract types and the shared edge toolkit |
| `contracts/` | OpenAPI, WebSocket, edge and topic contracts (the source of truth) |
| `db/` | Migrations and dev seed |
| `content/`, `data/` | Learn ATC lessons, facility geometry |
| `tools/` | Simulator, latency harness, load tests, drills, chaos |
| `infra/` | Docker Compose, Terraform, observability config |
| `docs/` | PRD, backend, business logic, design system, runbooks, store docs, decisions |

## Status

All work packages are implemented, WP0–WP15: core platform, live audio, ADS-B, ASR, replay, events, follow, search, Learn ATC, iOS, Android and hardening. Remaining before launch:

- Compile and run the Android app with Gradle.
- Record iOS and Android snapshot goldens.
- Run load and chaos tests against a staging stack.
- Apply the Terraform.

See [TASKS.md](TASKS.md) for progress and [docs/DECISIONS.md](docs/DECISIONS.md) for every deviation from the spec.

## Legal

Live audio comes only from Squelch-operated receivers. Canadian feeds stay hidden pending legal review. The schema forbids UK and Indian audio feeds. Third-party streams are never used. Aircraft data © adsb.lol contributors, [ODbL](https://opendatacommons.org/licenses/odbl/). Market rules ([docs/MARKETS_AND_LEGAL.md](docs/MARKETS_AND_LEGAL.md)) need telecom-law review before launch.

## License

Proprietary. All rights reserved.

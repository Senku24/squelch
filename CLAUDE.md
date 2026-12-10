# CLAUDE.md: Squelch (working name)

You are building **Squelch**, a live air traffic control (ATC) radio app: live airband audio, AI transcripts shown as speech balloons, the talking aircraft highlighted on a night airport map, follow-a-flight with automatic channel switching, replay, AI incident alerts, and a fair freemium paywall. It is an original product that matches the feature set of Enhanced Radar's "ATC – Live Air Traffic Radio". It is **not** a copy of that app's brand, name, logo, colours or copy.

Read this file fully before writing code. Then read the files in the order listed under "Read order".

## Read order

1. `IMPLEMENTATION.md`: what to build, in what order, and how each work package is accepted.
2. `TASKS.md`: the live checklist. Tick items as you finish them.
3. `docs/PRD.md`: product requirements, functional requirements FR-1 to FR-30, research and review analysis.
4. `docs/MARKETS_AND_LEGAL.md`: what each market may and may not have. Non-negotiable.
5. `docs/BACKEND.md`: services, data model, failure handling, authz, idempotence, SLOs.
6. `docs/BUSINESS_LOGIC.md`: attribution, AutoSwitch, event detection, ranking, tiers, paywall rules.
7. `docs/DESIGN_SYSTEM.md` and `docs/SCREENS.md`: the comic visual language and every screen's spec and states.
8. `contracts/`: OpenAPI, WebSocket, edge protocol and event-topic contracts. These are the source of truth for interfaces.
9. `db/schema.sql`: the starting schema. Migrations must keep its constraints.
10. `design/`: the approved screen designs (open `design/preview/index.html` in a browser).
11. `docs/ACCEPTANCE.md`: the scenarios that define "done".

## Non-negotiables

- **Markets:** USA, Canada, UK, India only. Live local ATC audio exists only for USA and Canada feeds. Canada feeds ship with `legal_status = 'pending_legal'` and are invisible until an admin flips them. **Never create, ingest or serve an audio feed for a UK or Indian facility.** The schema enforces this; do not weaken it.
- **Audio source:** our own receivers only. Never use, proxy, scrape or link LiveATC.net, Broadcastify or any third-party stream. Their terms forbid it.
- **ADS-B sources:** our own receivers and adsb.lol (ODbL: attribute "Aircraft data © adsb.lol contributors, ODbL" in the app's About screen and map corner). Do not use OpenSky, airplanes.live, adsb.fi or ADS-B Exchange community APIs in production; their terms are non-commercial.
- **Privacy:** drop FAA LADD and owner-blocked aircraft before storage. Never show a private owner's identity. Support deletion under PIPEDA, UK GDPR and India DPDP.
- **Never show a wrong highlight.** If attribution is unsure, show none.
- **Audio never waits on AI.** The live relay reads from ingest directly. Captions and highlights may degrade; audio may not.
- **Paywall ethics:** the app is usable free. The paywall always has a close button, shows price before any card entry, shows the trial timeline (today / day 5 reminder / day 7 billing) and sends the day-5 reminder. No weekly plan.
- **Brand:** working name "Squelch" is a placeholder; keep it in one constant (`APP_NAME`) so it can be renamed. Use the comic design system in `docs/DESIGN_SYSTEM.md`, not ATC's yellow.

## Stack (decided; change only with a written reason in `docs/DECISIONS.md`)

| Area | Choice |
| --- | --- |
| Monorepo | pnpm 12 workspaces + Turborepo 2 for TS (Node 26 LTS, TypeScript 7); Go modules under `services/`; Python under `services/asr` |
| iOS | Swift 6 (tools 6.0+, Xcode 27), SwiftUI, iOS 17+, MapLibre Native for the map with a custom style, AVPlayer for LL-HLS |
| Android | Kotlin 2.5 (JDK 25), Jetpack Compose, MapLibre Android, Media3 ExoPlayer for LL-HLS |
| Edge daemon, ingest, ADS-B fusion | Go 1.27 |
| API + WebSocket gateway | Go 1.27 (chi + coder/websocket, the maintained successor of nhooyr/websocket) |
| ASR + attribution + event classifier | Python 3.14, faster-whisper (fine-tunable), FastAPI for health only, Kafka client |
| Data | Postgres 18 + TimescaleDB 2.32, Redis 8, S3-compatible object storage |
| Events | Redpanda (Kafka API) |
| Billing | RevenueCat (iOS + Android SDKs, webhooks) |
| Push | APNs + FCM direct |
| Infra | Docker Compose for local; Terraform + managed Kubernetes or containers in one region; CDN with signed URLs |
| Observability | OpenTelemetry, Prometheus metrics, structured JSON logs |

## Repository layout to create

```
apps/ios/                 SwiftUI app
apps/android/             Compose app
apps/web-share/           tiny static/SSR page for shared clips and events (Next.js)
services/edge/            Go edge daemon (runs on the receiver box)
services/ingest/          Go ingest + VAD segmentation + packager feed
services/relay/           LL-HLS packager/origin config (Go or ffmpeg-based)
services/fusion/          Go ADS-B fusion daemon
services/api/             Go REST + WebSocket gateway, admin endpoints
services/asr/             Python ASR, parser, attribution, event classifier workers
services/notifier/        Go push worker
services/entitlements/    Go RevenueCat webhook + reconcile cron (may live inside api)
packages/contracts/       generated types from contracts/ (TS, Swift, Kotlin, Go)
db/migrations/            SQL migrations (start from db/schema.sql)
infra/                    docker-compose.yml, terraform/
content/lessons/          Learn ATC lesson scripts (YAML) + TTS build script
tools/simulator/          fake receiver that replays recorded audio + ADS-B for local dev and tests
```

## How to work

- Follow the work packages in `IMPLEMENTATION.md` in order. Each has acceptance checks; do not start the next until the current one passes them.
- Contracts first: change `contracts/` before code, regenerate types, then implement.
- Tests with every change: unit tests for logic, integration tests against Docker Compose, and the acceptance scenarios in `docs/ACCEPTANCE.md` as end-to-end tests where feasible.
- Use `tools/simulator` for all local development; never require real radio hardware to run tests.
- Keep secrets out of the repo. Use `.env.example` files listing every variable.
- Record any deviation from these docs in `docs/DECISIONS.md` (date, decision, reason).
- When something is ambiguous, check `docs/OPEN_QUESTIONS.md`; if it is listed, use the stated assumption and continue.

## Commands (create these and keep them working)

```
make dev            # docker compose up: postgres, redis, redpanda, minio, simulator, all services
make test           # all unit tests across languages
make e2e            # acceptance scenarios against the local stack
make lint           # golangci-lint, ruff, eslint, swiftlint, ktlint
make contracts      # regenerate types from contracts/
make migrate        # apply db/migrations
```

## Definition of done (every work package)

- Acceptance checks in `IMPLEMENTATION.md` pass, and related scenarios in `docs/ACCEPTANCE.md` pass.
- `make lint test` is clean.
- New endpoints and messages exist in `contracts/` first.
- Metrics and logs listed in `docs/BACKEND.md` exist for new components.
- UI matches `design/` and `docs/SCREENS.md`, including empty, loading, error, offline, free and premium states, Dynamic Type, VoiceOver/TalkBack labels and reduced motion.
- `TASKS.md` updated.

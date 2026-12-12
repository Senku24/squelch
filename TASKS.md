# Tasks

Tick each box when its acceptance checks in `IMPLEMENTATION.md` pass. Add sub-tasks freely; never delete a line, strike it through with a note instead.

## WP0 Repository, tooling, local stack
- [x] Monorepo skeleton per CLAUDE.md
- [x] Makefile targets: dev, test, e2e, lint, contracts, migrate
- [x] docker-compose with postgres+timescale, redis, redpanda, minio, simulator
- [x] CI pipeline
- [x] docs/DECISIONS.md started

## WP1 Contracts
- [x] OpenAPI codegen (Go, TS, Swift, Kotlin) — Swift/Kotlin via in-repo emitter, see DECISIONS; Kotlin not compiled locally (no Gradle)
- [x] WS and topic JSON Schemas + types
- [x] contracts/examples validated in CI

## WP2 Database
- [x] 0001_init migration from db/schema.sql
- [x] Dev seed (US, CA pending_legal, UK/IN airports without feeds)
- [x] Constraint and trigger tests

## WP3 Simulator
- [x] Edge-protocol speaking simulator
- [x] Six scenario files with TTS audio and ADS-B tracks

## WP4 Edge daemon
- [x] SDR input, squelch, Opus encode
- [x] mTLS stream, reconnect, health frames
- [x] 72 h ring buffer + backfill upload
- [x] systemd unit + watchdog

## WP5 Ingest and relay
- [x] Cert auth, per-feed lease, VAD segmentation
- [x] Object storage + transmission row + transmissions.closed
- [x] LL-HLS rt and d60 renditions, AAC fallback, signed URLs
- [x] Feed health + feed.health topic
- [x] Latency harness meets p50 < 3 s, p95 < 6 s (make latency, 4G profile: p50 1.93 s, p95 1.93 s, 25/25 beeps)

## WP6 API core and entitlements
- [x] Sessions, JWT, refresh
- [x] /v1/config, feeds, stream URLs by tier
- [x] RevenueCat webhook, store_event archive, reconcile cron
- [x] Replay quota, rate limits, problem+json

## WP7 ADS-B fusion
- [x] Own receivers + adsb.lol with circuit breaker
- [x] Kalman smoothing, phase of flight
- [x] Block list enforcement
- [x] positions WS + aircraft endpoint

## WP8 ASR and attribution
- [x] Streaming + final ASR, transcript upsert
- [x] Aviation normaliser and telephony table
- [x] Speaker role classifier
- [x] Attribution with threshold and margin
- [x] Labelling export

## WP9 Replay, clips, retention
- [x] History endpoint with tier windows (landed in WP6; clips and retention remain)
- [x] Clips + captioned MP4 + web-share page
- [x] Retention and orphan cleanup cron

## WP10 Events and push
- [x] Rules + LLM confirmation + dedupe + outbox
- [x] Review queue and admin page, kill switch, flags
- [x] Notifier with caps and quiet hours
- [x] Home feed ranking and view counts

## WP11 Follow and AutoSwitch
- [x] Facility geometry and frequency data
- [x] Follow endpoint + WS follow messages
- [x] Handoff parsing and gap state

## WP12 Search, requests, Learn ATC
- [x] Search with trigram indexes
- [x] Airport requests
- [x] Lessons format, TTS build, lesson API and progress

## WP13 iOS
- [x] Theme from tokens, fonts
- [x] Onboarding, Home, Player, Follow, Replay, Search, Paywall, Logbook, Settings, Requests, Learn ATC, UK/India home
- [x] Map layer, balloons, halos, trails, interpolation
- [x] Audio, background, CarPlay rule
- [x] RevenueCat paywall + trial reminder
- [x] Live Activity + widgets, deep links
- [x] Snapshot + UI tests

## WP14 Android
- [x] Same screen set in Compose
- [x] ExoPlayer, RevenueCat, FCM, Glance widgets, ongoing notification
- [x] Screenshot + UI tests

## WP15 Hardening
- [x] Spike and fan-out load tests
- [x] Kill switch drill
- [x] Privacy deletion and export
- [x] Store submissions, privacy labels, disclosures
- [x] SLO dashboards and alerts, chaos test

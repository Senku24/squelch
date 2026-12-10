# Acceptance scenarios

Given/When/Then scenarios that define done. A = backend/API, B = app UI, C = pipeline and resilience, L = legal and markets. Automate each as a test where noted; the rest are manual checks before release.

## A. API and entitlements

- **A1 Anonymous session.** Given a new device, when it calls `POST /v1/session` with storefront `US`, then it receives tier `free`, edition `US`, and a token expiring in 900 s.
- **A2 Free stream rendition.** Given a free user whose home feed is SFO Tower, when they request `/feeds/{SFO Tower}/stream`, then `rendition=rt`; when they request JFK Tower, then `rendition=d60` and `delay_seconds=60`.
- **A3 Premium stream.** Given a user with an active annual entitlement, when they request any live feed, then `rendition=rt`.
- **A4 Replay quota.** Given a free user, when they open 3 replays today, then the 4th `history` request returns 402 `replay_quota`; concurrent 4th and 5th requests both fail (atomic quota).
- **A5 Webhooks out of order.** Given RevenueCat sends RENEWAL (t=2) before INITIAL_PURCHASE (t=1), then the entitlement ends `active` with the later expiry; resending either event changes nothing.
- **A6 Tier window.** Given a monthly subscriber, when they request history from 3 days ago, then 402 `tier_window` with an upgrade context mentioning annual's 30 days.
- **A7 Search.** "UA 574", "UAL574", "N37513" and "SFO" each return the expected first result; a blocked tail returns nothing.
- **A8 Clip idempotency.** Two `POST /v1/clips` with the same Idempotency-Key return the same clip.
- **A9 Account deletion.** `DELETE /v1/me` removes the user's clips, alerts, progress and push tokens within 30 days; the entitlement record is retained only as required by tax law, unlinked from the device.

## B. App UI (XCUITest and Compose tests against the local stack)

- **B1 First run to audio.** Fresh install → Onboarding → "Start listening free" → audio plays within 30 s of launch with no paywall shown.
- **B2 Skip onboarding.** Skip lands on Home with a pinned airport.
- **B3 Balloons.** During `normal_tower.yaml`, an ATC balloon anchors to the tower icon and a pilot balloon anchors to the talking aircraft; words reveal in sync with audio; previous balloon fades when the next starts.
- **B4 Unsure attribution.** In the ambiguous scenario no halo appears and the pilot balloon has no tail to an aircraft.
- **B5 Follow + AutoSwitch.** Following UAL574 in `handoff_approach_to_tower.yaml` shows the "Meanwhile…" box and the channel switches to Tower without cutting a transmission.
- **B6 Gap state.** Following into an uncovered sector shows the gap message with ETA; audio does not go silent without explanation.
- **B7 Free follow limit.** A free user following for 2 minutes sees the paywall; closing it returns to the map with the follow still visible.
- **B8 Paywall.** Annual is preselected; the trial timeline shows Today / Day 5 / Day 7 with the local price; choosing the flight pass replaces the timeline with "Nothing renews"; close button always works; Restore present.
- **B9 Purchase.** Sandbox purchase of annual unlocks real-time audio and captions immediately, and schedules a day-5 local notification.
- **B10 Replay.** Opening the Mayday event shows the burst, the red trail and balloons; scrubbing keeps audio, map and balloons aligned.
- **B11 Offline and degraded.** Turning off the network shows the offline caption box; stopping the simulator feed shows OFF AIR within 60 s.
- **B12 Accessibility.** All screens pass with VoiceOver/TalkBack labels, Dynamic Type XXL without clipping, and reduced motion (no halos, typing or pop-in).
- **B13 Background audio.** Leaving the app keeps audio playing with lock-screen controls; with "Stop audio when I leave the app" on, it stops.
- **B14 Car rule.** Connecting to CarPlay or a car Bluetooth system never auto-starts audio.
- **B15 Logbook.** Listening 5 minutes starts a streak; the Mayday scenario awards "First Mayday" with the stamp animation.

## C. Pipeline and resilience

- **C1 Latency.** On the local stack with a throttled 4G profile, air-to-ear p50 < 3 s and p95 < 6 s; caption p95 < 1.5 s after transmission end.
- **C2 Receiver drop.** `receiver_drop.yaml`: feed offline within 60 s; after reconnect, backfill fills the archive gap; live playlist never contains backfill.
- **C3 Stuck squelch.** `stuck_squelch.yaml`: feed degraded and auto-muted within 60 s; recovers after re-squelch.
- **C4 Events.** `mayday_bird_strike.yaml`: exactly one published event after review, one push per subscriber, top of Home; replaying the scenario creates no duplicates.
- **C5 Go-around.** `go_around.yaml`: a medium `go_around` event published without review.
- **C6 Redpanda down.** Stopping Redpanda pauses captions and highlights while audio continues; restarting resumes without duplicates.
- **C7 adsb.lol outage.** Simulated 500s keep own-receiver aircraft flowing; the circuit breaker opens and closes.
- **C8 Spike.** 100x listeners on one feed via CDN replay: origin request rate stays flat (collapsing works); WebSocket tier sheds captions before positions before nothing else.

## L. Legal and markets

- **L1 No UK/IN audio.** Inserting a feed with market UK or IN fails at the database.
- **L2 Canada pending.** A Canadian feed with `pending_legal` is invisible in `/feeds` and returns 404 for stream.
- **L3 Kill switch.** Setting a live feed to `disabled` stops new stream URLs immediately and ends playback within 60 s on a connected client; the action appears in `audit_log`.
- **L4 Editions.** A UK storefront session gets edition UK, `local_audio_available=false`, the notice on Home, GBP prices, and can still play a US feed.
- **L5 Block list.** A blocked icao24 never appears in positions, search, highlights or replays.
- **L6 Attributions.** The About screen shows OpenStreetMap and adsb.lol ODbL attributions and font licences.

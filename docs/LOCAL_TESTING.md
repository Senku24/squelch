# Testing Squelch locally

A step-by-step guide to run and check every part of Squelch on one machine. No radio hardware is needed: the simulator stands in for a real receiver. Work through the sections in order. Each step says what you should see.

## 0. Prerequisites

| Tool | Install (macOS) | Needed for |
| --- | --- | --- |
| Docker Desktop | docker.com | the whole stack |
| Go 1.27, Node 26 + pnpm, Python 3.14 | `brew install go node pnpm python@3.14` | tests, tools, web app |
| ffmpeg, libopus | `brew install ffmpeg opus` | simulator audio, edge daemon, latency test |
| jq, websocat | `brew install jq websocat` | reading API responses, WebSocket checks |
| Xcode + XcodeGen | App Store; `brew install xcodegen` | iOS app (section 11) |
| JDK 25, Gradle, Android Studio | `brew install openjdk gradle` | Android app (section 12) |

Run these once:

```sh
cp .env.example .env
pnpm install
make asr-venv
```

## 1. Automated tests (do these first)

| Command | Covers | Pass looks like |
| --- | --- | --- |
| `make lint test` | Unit tests and lint for Go, Python, TypeScript and Swift | exits 0; "All checks passed!" from ruff |
| `make e2e SIM_SPEED=20` | All 7 simulator scenarios, plus the edge daemon (network cut, backfill, stuck squelch) | every scenario `PASS`; `ok …/services/edge/e2e` |
| `make e2e-stack SIM_SPEED=10` | Ingest, ADS-B fusion and API against real Postgres, Redis, Redpanda and MinIO | every package `ok` |

## 2. Start the full stack

```sh
make dev
docker compose -f infra/docker-compose.yml ps
```

You should see 14 services, all `healthy` except the simulator, which has no health check. The first start downloads the Whisper speech models, so allow a few minutes.

Set some shell variables for the rest of this guide:

```sh
API=http://localhost:8080/v1
ADMIN=dev-admin-token-change-me-0123456789abcdef     # matches ADMIN_DEV_TOKEN; development only
SFO=0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b             # SFO Tower: the simulator's main feed
YYZ=30000000-0000-7000-8000-000000000010             # Toronto: a Canadian feed, pending legal review
session() { curl -s $API/session -H 'Content-Type: application/json' \
  -d "{\"device_id\":\"$1\",\"storefront\":\"USA\",\"platform\":\"ios\",\"app_version\":\"1.0.0\"}"; }
S=$(session manual-device-01); TOKEN=$(echo "$S" | jq -r .access_token); USER_ID=$(echo "$S" | jq -r .user.id)
echo "$S" | jq .user        # "tier": "free"
```

## 3. Live audio, free and premium

| Check | Command | Expect |
| --- | --- | --- |
| Feed list | `curl -s -H "Authorization: Bearer $TOKEN" $API/feeds \| jq '.feeds[].label'` | US feeds only; no YYZ |
| Free stream grant | `curl -s -H "Authorization: Bearer $TOKEN" $API/feeds/$SFO/stream \| jq '{rendition,delay_seconds}'` | `"d60"`, `60` |
| Listen | `ffplay -nodisp "$(curl -s -H "Authorization: Bearer $TOKEN" $API/feeds/$SFO/stream \| jq -r .url)"` | simulated SFO Tower radio calls |
| Canada hidden | `curl -s -o /dev/null -w '%{http_code}\n' -H "Authorization: Bearer $TOKEN" $API/feeds/$YYZ` | `404` |

To upgrade the user to premium, send a fake RevenueCat purchase webhook, then sign in again:

```sh
NOW=$(($(date +%s)*1000)); YEAR=$((NOW + 31536000000))
curl -s $API/webhooks/revenuecat -H 'Authorization: Bearer dev-rc-webhook-secret' -H 'Content-Type: application/json' -d "{
  \"api_version\":\"1.0\",\"event\":{\"id\":\"ev-$NOW\",\"type\":\"INITIAL_PURCHASE\",\"app_user_id\":\"$USER_ID\",
  \"product_id\":\"squelch_annual\",\"period_type\":\"NORMAL\",\"purchased_at_ms\":$NOW,\"expiration_at_ms\":$YEAR,
  \"event_timestamp_ms\":$NOW,\"store\":\"APP_STORE\",\"environment\":\"SANDBOX\",
  \"original_transaction_id\":\"otx-$NOW\",\"transaction_id\":\"tx-$NOW\"}}"        # {"ok":true}
S=$(session manual-device-01); TOKEN=$(echo "$S" | jq -r .access_token); echo "$S" | jq '.user|{tier,product}'
curl -s -H "Authorization: Bearer $TOKEN" $API/feeds/$SFO/stream | jq '{rendition,delay_seconds}'   # "rt", 0
```

## 4. Captions, highlights and positions (WebSocket)

```sh
websocat "ws://localhost:8080/v1/ws?token=$TOKEN"
```

Paste one subscription per line:

```json
{"type":"subscribe","channel":"feed","feed_id":"0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b"}
{"type":"subscribe","channel":"bbox","bbox":[-123,37.2,-121.8,38]}
```

You should see:
- **`positions`:** about once a second.
- **`caption`:** messages whose `words` match the radio calls.
- **`highlight`:** messages whose `icao24` is the talking aircraft. When attribution is unsure, `icao24` is `null`; the app never guesses.

Free users get delayed highlights and an `upgrade_required` message instead of captions.

## 5. Replay, search, follow and clips (premium token)

```sh
FROM=$(date -u -v-5M +%Y-%m-%dT%H:%M:%SZ); TO=$(date -u +%Y-%m-%dT%H:%M:%SZ)
curl -s -H "Authorization: Bearer $TOKEN" "$API/feeds/$SFO/history?from=$FROM&to=$TO" | jq '.transmissions[0]'
curl -s -H "Authorization: Bearer $TOKEN" "$API/positions?bbox=-122.6,37.4,-122.1,37.8&from=$FROM&to=$TO" | jq '.aircraft|length'
curl -s -H "Authorization: Bearer $TOKEN" "$API/search?q=UA%20574" | jq '.flights[0].callsign'      # "UAL574"
curl -s -H "Authorization: Bearer $TOKEN" $API/aircraft/a4c2f1/follow | jq '{state,to_label,reason}'
```

Make a 15-second clip, then open the share page it returns:

```sh
CF=$(date -u -v-2M +%Y-%m-%dT%H:%M:%SZ); CT=$(date -u -v-2M -v+15S +%Y-%m-%dT%H:%M:%SZ)
curl -s -X POST $API/clips -H "Authorization: Bearer $TOKEN" -H "Idempotency-Key: clip-$(date +%s)" \
  -H 'Content-Type: application/json' -d "{\"feed_id\":\"$SFO\",\"from\":\"$CF\",\"to\":\"$CT\"}" | jq '{status,share_url}'
```

`status` moves from `pending` to `ready` within about 10 s. Open the `share_url` (on `localhost:3100`) in a browser.

To test AutoSwitch (follow-a-flight changing frequency), play the handoff scenario and follow `a4c2f1`. It should move from NorCal Approach to SFO Tower:

```sh
SIM_SCENARIO=handoff_approach_to_tower docker compose -f infra/docker-compose.yml up -d simulator
```

## 6. Incident alerts end to end

1. Play the mayday scenario. The mayday call comes about 90 s in.

   ```sh
   SIM_SCENARIO=mayday_bird_strike docker compose -f infra/docker-compose.yml up -d simulator
   ```

2. After about 2 minutes, check the review queue. High-severity events wait for a human reviewer.

   ```sh
   curl -s -H "Authorization: Bearer $ADMIN" $API/admin/review | jq '.events[]|{id,title,severity}'
   ```

3. Approve the mayday event:

   ```sh
   EV=<event id>
   curl -s -X POST $API/admin/review/$EV -H "Authorization: Bearer $ADMIN" \
     -H 'Content-Type: application/json' -d '{"decision":"confirm"}'
   ```

4. Check that it was published:
   - **Home feed:** `curl -s -H "Authorization: Bearer $TOKEN" $API/feed/home | jq '.sections[0].cards[0].title'`
   - **Share page:** open `http://localhost:3100/e/$EV`. It shows the title, quote and airport, never the aircraft's identity.
   - **Notifier:** `curl -s 127.0.0.1:9117/metrics | grep push_fanout_total`. You should see `no_match` until a device registers for push alerts.

5. Switch back to the normal scenario:

   ```sh
   docker compose -f infra/docker-compose.yml up -d simulator
   ```

Without `LLM_API_KEY` the classifier runs rules only. That is fine for local testing.

> **Known issue:** you may see two events for one mayday: a "squawking 7700" event from ADS-B and a "Mayday …" event from the radio call. The small development speech model sometimes mishears the callsign (for example "Delta" as "melt"). The two can then only be linked by a later call, and events that already exist are never merged. Reject the duplicate in review.

## 7. Admin console and kill switch

The containerised web app runs in production mode, which turns off the dev sign-in, so run it on the host instead:

```sh
docker compose -f infra/docker-compose.yml stop web-share
cp apps/web-share/.env.example apps/web-share/.env.local
pnpm --filter web-share dev                     # http://localhost:3100/admin, sign in with the $ADMIN token
```

Check:
- **Review:** approve or reject events.
- **Feeds:** YYZ shows as pending legal; you can't make it live without a sign-off reference.
- **Flags:** edit a flag, such as `free_delay_seconds`.

Turn a feed off and on again:

```sh
curl -s -X PUT $API/admin/feeds/$SFO/legal-status -H "Authorization: Bearer $ADMIN" \
  -H 'Content-Type: application/json' -d '{"legal_status":"disabled","reason":"manual test"}'
curl -s -o /dev/null -w '%{http_code}\n' -H "Authorization: Bearer $TOKEN" $API/feeds/$SFO     # 404
curl -s -X PUT $API/admin/feeds/$SFO/legal-status -H "Authorization: Bearer $ADMIN" \
  -H 'Content-Type: application/json' -d '{"legal_status":"live"}'
```

Or run the scripted drills:
- **Kill-switch drill:** `SQUELCH_ADMIN_TOKEN=$ADMIN make drill-killswitch`. The feed stops within 60 s and is restored afterwards.
- **Legal drill:** `make drill-legal`. Inserting UK or Indian feeds must be rejected by the database; Canadian feeds stay hidden.

When you finish, stop the host web app with Ctrl-C and run `docker compose -f infra/docker-compose.yml start web-share`.

## 8. Learn ATC, logbook and privacy

| Check | Command | Expect |
| --- | --- | --- |
| Lessons | `curl -s -H "Authorization: Bearer $TOKEN" $API/lessons \| jq '.lessons[].title'` | lesson titles for your edition |
| Logbook | `curl -s -H "Authorization: Bearer $TOKEN" $API/me/logbook \| jq .` | stats and stamps |
| Data export | `curl -s -H "Authorization: Bearer $TOKEN" $API/me/export \| jq 'keys'` | your personal data as JSON |
| Account deletion | `curl -s -X DELETE -H "Authorization: Bearer $TOKEN" $API/me -w '%{http_code}\n'` | `202`: deletion is scheduled and completes within 30 days |
| Blocked aircraft never stored | `make blockaudit` | exits 0 |

Run account deletion last, or create a new session afterwards.

## 9. Observability

```sh
make obs-up
```

| Tool | Address |
| --- | --- |
| Grafana | http://localhost:3000 (admin / admin) |
| Prometheus | http://localhost:9090 (targets should all be UP) |
| Alertmanager | http://localhost:9093 |

Each service serves `/metrics` on its own port:

| Service | Port |
| --- | --- |
| ingest | 9111 |
| relay | 9112 |
| API | 9113 |
| fusion | 9114 |
| speech-to-text (ASR) | 9115 |
| events | 9116 |
| notifier | 9117 |
| clip worker | 9118 |

## 10. Latency, load and chaos

| Command | What it checks | Pass |
| --- | --- | --- |
| `make latency` | Air-to-ear delay over a simulated 4G link, about 2 min | p50 < 3 s and p95 < 6 s |
| `make loadtest-cdn ARGS="--api http://localhost:8080 --feed $SFO --profile const --base-rps 50"` | Listener spike against the relay | SLO checks pass; report in `--out` |
| `make loadtest-ws ARGS="--api http://localhost:8080 --conns 2000 --hold 1m"` | WebSocket fan-out | SLO checks pass |
| `make chaos` | Receiver drop, ASR down, Redpanda down and more, about 10 min, needs `make obs-up` | "all scenarios passed"; audio keeps playing throughout |

Keep local load modest: a laptop can't stand in for the staging targets in the loadtest README.

## 11. iOS app

```sh
cd apps/ios
cp Config/Secrets.xcconfig.example Config/Secrets.xcconfig
```

Delete the `SQUELCH_API_BASE_URL` and `SQUELCH_WS_URL` lines from `Config/Secrets.xcconfig`. Otherwise the app points at the example production URLs instead of `localhost:8080`. Then:

```sh
xcodegen generate && open Squelch.xcodeproj
```

Run the `Squelch` scheme on an iPhone simulator while `make dev` is running.

Walk through:
1. Onboarding.
2. Home.
3. Player: tap SFO Tower; you should hear audio, see caption balloons and see the talking aircraft highlighted.
4. Follow.
5. Replay.
6. Search: try `UA 574`.
7. Logbook.
8. Paywall: check it has a close button, shows prices first and shows the today / day 5 / day 7 trial timeline.
9. Settings: delete account.

Also try larger text sizes, VoiceOver and Reduce Motion.

RevenueCat purchases need a sandbox key. Without one, the app stays fully usable on the free tier.

## 12. Android app (never compiled yet; expect first-build fixes)

```sh
cd apps/android
gradle wrapper --gradle-version 9.2.1
cp local.properties.example local.properties        # set sdk.dir
./gradlew testDebugUnitTest ktlintCheck
./gradlew installDebug                              # with an emulator running
```

The emulator reaches the local API at `10.0.2.2:8080`. Walk through the same screens as on iOS, with TalkBack. Run `./gradlew recordPaparazziDebug` once to record snapshot goldens.

## 13. Reset or stop

| Command | Effect |
| --- | --- |
| `make dev-down` | Stop the stack and keep the data |
| `docker compose -f infra/docker-compose.yml down -v` | Stop and wipe all data; the next `make dev` re-seeds it |

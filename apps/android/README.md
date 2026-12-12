# Android app (WP14)

Jetpack Compose client for the live ATC radio app: night airport map (MapLibre), live LL-HLS audio (Media3, background playback with a media notification), comic speech balloons, follow with AutoSwitch, replay, clips, alerts (FCM), Learn ATC lessons, logbook, a RevenueCat paywall and Glance widgets. The brand name comes from one property, `squelch.appName` in `gradle.properties`.

## Build and run

Needs JDK 25 and the Android SDK (compileSdk 36). The Gradle wrapper jar is not committed. Create it once:

```sh
cd apps/android
gradle wrapper --gradle-version 9.2.1
cp local.properties.example local.properties   # set sdk.dir, optional keys
./gradlew assembleDebug                         # app/build/outputs/apk/debug
./gradlew testDebugUnitTest ktlintCheck         # unit tests + lint
./gradlew recordPaparazziDebug                  # first time: record snapshot goldens
./gradlew verifyPaparazziDebug                  # afterwards: compare snapshots
```

Run the backend with `make dev` at the repo root. The emulator reaches it at `10.0.2.2` (the default endpoints). Cleartext HTTP is allowed only for `10.0.2.2` and `localhost`.

## Configuration

| Setting | Where | Notes |
| --- | --- | --- |
| `squelch.revenuecatKey` | `local.properties` or `-P` | RevenueCat public Google Play key. Empty: purchases are off and the app stays usable free. |
| `app/google-services.json` | not in repo | Firebase config for FCM push. Without it the build works with push turned off (`BuildConfig.FCM_ENABLED=false`). |
| `squelch.apiBaseUrl`, `squelch.wsUrl` | `gradle.properties` / `local.properties` | REST base (ends in `/v1/`) and WebSocket URL. |
| `squelch.shareHost` | same | Host for app links `/c/`, `/e/` and `/a/` (assetlinks served by `apps/web-share`). |
| `squelch.mapTilesUrl`, `squelch.mapGlyphsUrl` | same | Vector tiles and glyphs for the night style. If they are empty, the map draws only background and aircraft. |
| `squelch.appName`, `squelch.applicationId`, `squelch.urlScheme` | `gradle.properties` | Rename the app in one place. |

## Layout

- `core/`: networking (OkHttp, kotlinx.serialization, generated contract types from `packages/contracts/kotlin`, which are compiled in as a source dir), session and Keystore token store, the WebSocket client, DataStore prefs.
- `domain/`: pure rules with unit tests: tiers, paywall, highlight/balloons, caption timing, AutoSwitch timing, replay timeline, deep links.
- `audio/`: `PlaybackService` (MediaSessionService) and `AudioController`. Audio never waits for captions or the WebSocket.
- `ui/`: comic components, the map, and one package per screen. Navigation uses type-safe routes in `ui/nav`.
- `di/AppContainer.kt`: manual dependency injection.

Deep links: `squelch://feed/{id}`, `event/{id}`, `clip/{slug}`, `aircraft/{icao24}`, `airport/{ICAO}`, `paywall`. App links: `https://<shareHost>/c/{slug}`, `/e/{id}`, `/a/{ICAO}`.

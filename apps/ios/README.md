# Squelch iOS

SwiftUI app (iOS 17+, Swift 6): live airband audio over LL-HLS, caption balloons on a night airport map,
follow-a-flight with AutoSwitch, replay, alerts, Learn ATC, and the fair paywall. Spec: `docs/SCREENS.md`,
`docs/BUSINESS_LOGIC.md`, `design/`.

## Layout

| Path | What |
| --- | --- |
| `SquelchKit/` | Swift package. `SquelchCore`: REST/WS clients, business rules, view models, fixtures. `SquelchUI`: theme, comic components, every screen. Builds and tests on macOS. |
| `Squelch/` | App target: entry point, AVPlayer audio, RevenueCat, MapLibre basemap + night style, notifications, location, Live Activity, App Intents. |
| `SquelchWidgets/` | Widget extension: pinned airports (home + lock screen) and the followed-flight Live Activity. |
| `Shared/` | Code compiled into both the app and the widget (Live Activity attributes). |
| `SquelchSnapshotTests/`, `SquelchUITests/` | Snapshot tests (references not recorded yet) and XCUITest acceptance skeletons. |
| `Config/` | xcconfig build settings. Secrets go in `Config/Secrets.xcconfig` (git-ignored). |
| `project.yml` | XcodeGen spec. The `.xcodeproj` is generated and git-ignored. |

## Build and run

```sh
brew install xcodegen                       # once
cp Config/Secrets.xcconfig.example Config/Secrets.xcconfig   # fill in team, keys, URLs
xcodegen generate                           # creates Squelch.xcodeproj
open Squelch.xcodeproj                      # run the "Squelch" scheme
```

Command line:

```sh
xcodebuild -project Squelch.xcodeproj -scheme Squelch -destination 'generic/platform=iOS Simulator' build
cd SquelchKit && swift build && swift test  # package logic, no simulator needed
```

The default config points at the local stack from `make dev` (`http://localhost:8080/v1`), which the
simulator reaches directly. Launch with `-UITestFixtures` to run on fixture data with no backend.

## Configuration

All values are xcconfig settings (defaults in `Config/Shared.xcconfig`, overrides in `Config/Secrets.xcconfig`)
copied into Info.plist and read by `AppEnvironment.fromBundle`.

| Setting | Purpose |
| --- | --- |
| `SQUELCH_API_BASE_URL`, `SQUELCH_WS_URL` | REST base and WebSocket URL (`/v1`, `/v1/ws`). |
| `SQUELCH_WEB_HOST` | Share/universal-link host; associated domain `applinks:` for `/c/*`, `/e/*`, `/a/*`. |
| `SQUELCH_TILES_URL`, `SQUELCH_GLYPHS_URL` | Vector tiles and glyphs for the MapLibre night style. Empty tiles URL = built-in canvas basemap. |
| `REVENUECAT_API_KEY`, `REVENUECAT_ENTITLEMENT` | RevenueCat public SDK key and entitlement id (`premium`). Empty key = purchases off, app stays free. |
| `SQUELCH_DEVELOPMENT_TEAM`, `SQUELCH_BUNDLE_ID`, `SQUELCH_APP_GROUP`, `SQUELCH_APS_ENVIRONMENT` | Signing, bundle id, App Group shared with the widget, push environment. |

The brand name lives in one constant, `APP_NAME` (`SquelchKit/Sources/SquelchCore/AppInfo.swift`), plus
`SQUELCH_DISPLAY_NAME` for the home-screen label.

## Links

- `squelch://feed/{id}`, `squelch://event/{id}`, `squelch://clip/{id}`, `squelch://airport/{ICAO}`, `squelch://aircraft/{icao24}`, `squelch://premium`
- Universal links on `SQUELCH_WEB_HOST`: `/c/{id}` clip, `/e/{id}` event, `/a/{ICAO}` airport.

## Fonts

Bangers and Inter (OFL) are not in `design/`, so none ship. See `Squelch/Resources/Fonts/README.md`; the app
falls back to system fonts until they are added.

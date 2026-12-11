# Screenshots

Sources: `design/` and `docs/SCREENS.md`. Capture from the app against the local stack running the simulator (no real user data; callsigns from simulator scenarios). Never show a private aircraft's owner, a real user name, or a UK/Indian audio feed (there are none). Captions on the frames follow the comic design system (`docs/DESIGN_SYSTEM.md`), not the incumbent's yellow.

## Required sizes

| Platform | Device class | Size (portrait px) |
| --- | --- | --- |
| iOS | iPhone 6.9" (required) | 1320 × 2868 |
| iOS | iPhone 6.5" | 1284 × 2778 (or let App Store Connect scale from 6.9") |
| iOS | iPad 13" (if iPad supported) | 2064 × 2752 |
| Android | Phone | 1080 × 1920 minimum, 9:16 (use 1440 × 3120) |
| Android | 7" and 10" tablet (if supported) | 1200 × 1920 and 1600 × 2560 |
| Play | Feature graphic | 1024 × 500 |

## Shot list (same order on both stores, up to 10)

| # | Screen (SCREENS.md) | State to capture | Frame caption |
| --- | --- | --- | --- |
| 1 | §3 Live player (`Player`) | `normal_tower.yaml`: ATC balloon on the tower, pilot balloon on the talking aircraft (halo), ON AIR pill, premium | "Hear the tower. See who's talking." |
| 2 | §2 Home feed (`Main`) | For You row, a Mayday event card, Busy now | "Every emergency, the moment it happens" |
| 3 | §4 Follow (`Follow`) | `handoff_approach_to_tower.yaml`: "Meanwhile…" box, AutoSwitch to Tower | "Follow a flight. We switch frequencies for you." |
| 4 | §5 Replay (`Replay`) | Mayday event: burst, red trail, balloons, scrubber | "Rewind any moment" |
| 5 | §4 Follow gap state | Gap message with ETA | "No silent surprises: we tell you when coverage drops" |
| 6 | §9 Logbook | Streak + First Mayday stamp | "Your listening logbook" |
| 7 | §10 Learn ATC | A lesson with phraseology cards | "Learn to understand ATC" |
| 8 | §6 Paywall (`Paywall`) | Annual preselected, trial timeline visible, close button | "Free to listen. Premium when you want it live." |
| 9 | §1 Onboarding coverage panel | "3 airports near you are on air" | "Live airports near you" |
| 10 | §8 Edition home (UK) | **UK/IN store listings only:** map, airport maps, notice "No live local ATC audio in the UK" | "Maps and lessons for UK airports. US live audio included." |

**Per-storefront rules:** UK and India listings must not show a UK or Indian airport with live audio. Use shot 10 for them, and use US airports in shots 1–4 with the caption "Live from US airports". Prices are never shown in screenshots (shot 8 uses the store's local price at capture time, or blur the amounts).

**Accessibility shot (optional, App Store "Accessibility" section):** shot 1 at Dynamic Type XXL with captions as large text.

App preview video (optional, 15–30 s): the live player with audio, the balloons revealing, the halo moving, then Follow switching channels. Use only audio from our own receivers or the simulator.

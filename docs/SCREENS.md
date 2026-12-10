# Screens

Every screen, its layout top to bottom, data sources, interactions and states. Visual reference: `design/preview/<Screen>.html`. Components and tokens: `docs/DESIGN_SYSTEM.md`. Device baseline: 390 × 844 pt; must work from 375 pt wide (iPhone SE/mini) to tablets (iPad: map left, sheet as a right column ≥ 380 pt).

Navigation has no tab bar. Home feed is the root; the player is a full-screen push; search, paywall and settings are modal sheets. A mini player persists on every screen while audio plays.

---

## 1. Onboarding (`Onboarding`)

Purpose: get a new user to live audio in under 30 s and show coverage before any price.

Layout:
1. Progress pill (step 1 of 2) left; **Skip** button right (goes to Home feed with the nearest covered airport pinned if location was granted, otherwise the most-listened airport in the user's edition).
2. Display headline: "Hear the tower. See the plane. Read every word."
3. Three-panel comic strip: "Tower talks / Live from the airport", "Plane answers / It lights up on the map", "You hear it / About 3 s behind real life". Each panel has a mini map scene.
4. Coverage panel: "N airports near you are on air" with up to 3 rows: code, name, distance, live dot. Requires location (asked here with a plain pre-prompt: "Find live airports near you"). Without location: "Popular right now" list.
5. Primary: "Start listening free" → Live player on the first airport, audio starts. Secondary: "Pick another airport" → search.
6. Step 2 (not drawn, reuse styles): notifications pre-prompt "Get Mayday alerts for <airport>" with Allow / Not now. Home airport is set to the chosen airport.

States: location denied (popular list), no coverage within 300 km (shows 3 most-listened airports and "Request your airport"), offline (retry panel).
Edition: UK/India users see "Live traffic near you" with ADS-B counts instead of audio rows, and the CTA "Open the live map".

## 2. Home feed (`Main`)

Layout:
1. Wordmark "SQUELCH" (Bangers, ink text-shadow); icon buttons: Search, Logbook.
2. Well switch: Live now | Near me | Alerts (with unread count).
3. "Pinned": horizontal scroller of airport cards (code, city, listener count, live dot). Long-press to unpin; last card "+ Pin" opens search.
4. "Happening now": top event card (map thumbnail with trail + halo, quoted balloon, optional MAYDAY burst, metadata "SFO · 8 min ago · 12,408 views", headline).
5. Two half-width event panels (e.g. Go-around, Banter) with type in Bangers and a quoted line.
6. Further sections as the user scrolls: Busy now, Banter, Top replays.
7. Mini player (paper bar): play/pause (cyan), "JFK Tower 119.1", latest transcript line (premium) or "Listening 60 s behind" (free), waveform.

Data: `GET /v1/feed/home`, `GET /v1/feeds?pinned=true`, WebSocket `feed_status` for live dots and listener counts.
Interactions: pull to refresh; tap card → Replay at event; tap airport → Player; switch "Near me" filters by distance; "Alerts" shows alert history.
States: first launch with no pins (cards for nearby/popular), loading skeleton panels (paper with 40% ink lines), offline banner caption box "Heads up… you're offline", empty alerts ("No alerts yet. We'll tell you when something happens at <home airport>").

## 3. Live player (`Player`)

Layout:
1. Full-bleed night map (MapLibre) with aircraft, tags, tower icon, halos, trails.
2. Header: back, airport title chip ("SFO San Francisco Intl"), ON AIR pill. Right column: 3D toggle, Recenter on speaker.
3. Balloons: ATC balloon anchored to the tower icon, pilot balloon anchored to the talking aircraft; text reveals word by word. Max one ATC + one pilot balloon visible.
4. Bottom sheet: play/pause, channel name (Bangers) + frequency, listener count, "Transcript" button (opens the log); well switch of the airport's channels (Ground, Tower, Approach, ATIS, Center…), horizontally scrollable if more than 4.

Data: `GET /v1/feeds/{id}/stream` (LL-HLS), WebSocket `caption`, `highlight`, `positions`, `feed_status`.
Interactions: tap aircraft → Follow; drag the map (works on first touch) → camera auto-follow pauses 10 s, recenter button appears; pinch/rotate; long-press a balloon → copy text / share moment; swipe sheet up → transcript log.
States:
- Free (not home airport): banner chip in sheet "60 s behind · Go live", no balloons text (balloons show "· · ·" dots with the speaker label) and highlight on delay; tapping "Go live" opens Paywall.
- Feed degraded: ON AIR becomes grey "STATIC" pill; caption box "Heads up… the receiver is noisy right now".
- Feed offline: "OFF AIR" pill, sheet shows "Back soon. Last heard 3 min ago" and other channels.
- Captions delayed (ASR lag): small "Words catching up" label on balloons.
- No aircraft match: balloon floats without a tail at the bottom of the map area.

## 4. Follow (`Follow`)

Layout:
1. Map with violet trail, halo and violet tag on the followed aircraft.
2. Header: back, "Following UAL 574" violet chip, ON AIR pill.
3. Caption box (on hand-off): "Meanwhile… NorCal Approach handed UAL 574 to SFO Tower 120.5. We switched with it."
4. Balloon from the followed aircraft (violet dot) and ATC balloons addressed to it.
5. Follow sheet: airline logo square, callsign (Bangers 30), type and route, Following toggle (violet); two stat boxes Ground speed and Altitude with rolling digits and sparklines; one-line AI summary with age; current channel with waveform; "Flight log" button.

Data: `GET /v1/aircraft/{id}`, `GET /v1/aircraft/{id}/follow`, WebSocket `follow`, `positions`, `caption`, `highlight`.
Interactions: Following toggle stops following (map stays); Flight log opens the per-flight transcript (premium; free users see paywall); tapping elsewhere on the map never drops the follow, a chip at the top returns to the aircraft.
States: gap ("No coverage on this leg. We'll pick it up at Oakland Center in about 6 min"), landed ("Landed on 28L at 9:41. Keep following on Ground?"), lost signal ("Last seen 2 min ago near …"), free user after 2 minutes (paywall sheet over the map, closable).
Live Activity / widget: callsign, route, altitude, current controller, last line.

## 5. Replay (`Replay`)

Layout:
1. Map at the event time with the aircraft trail (red for emergencies), halo, tag; MAYDAY burst top-left for emergencies.
2. Top panel: "Replay · SFO · 12,408 views", title, "Back to live".
3. Balloons for the conversation at the playhead.
4. Sheet: timeline strip (transmission capsules: ink = ATC, white = pilot; red playhead; start, playhead time, end), play/pause, −15 s, +15 s, download, share.

Data: `GET /v1/feeds/{id}/history`, `GET /v1/positions`, `GET /v1/events/{id}`.
Interactions: drag timeline to scrub (map, balloons and audio stay in sync); tap a capsule to jump; share creates a link at the playhead (`POST /v1/clips` or timestamp link); download creates a clip (premium).
States: free with quota left ("2 of 3 free replays left today" chip), quota used (paywall), outside window (402 → "Annual members can rewind 30 days"), audio expired ("This clip is older than 30 days").

## 6. Paywall (`Paywall`, modal, scrolls)

Layout (from the design):
1. Close (X) top right, always.
2. Headline: "Hear it live, not a minute late".
3. Comparison: two panels side by side: **Free** (grey plane, dotted balloon "· · ·", "60 s behind, no words") and **Premium** (talking plane with halo, balloon "Cleared", ON AIR pill, "Live, every word").
4. What you get: four rows with icons: Live, not 60 seconds late; Follow any flight; Rewind 30 days; Mayday alerts.
5. Plans: Annual (preselected, "Best value" sticker, "Works out to $4.17 a month"), Monthly ("Cancel any month"), Flight pass ("One trip. Never renews"). Prices from RevenueCat in local currency.
6. Trial timeline (trial plans only): Today: Everything unlocked → Day 5: We send a reminder → Day 7: <price> billed unless you cancel. For the flight pass: "Pay once, listen for 24 hours, done. Nothing renews."
7. CTA: "Start my free week" or "Buy flight pass for $1.99".
8. "Keep listening free" link; Restore purchase, Terms, Privacy.

Entry points: Go live chip, Follow after 2 minutes, Flight log, Download, Replay quota, Settings → Premium. Context line under the headline may name the entry point ("Follow UAL 574 all the way to the gate").
States: purchasing (button spinner, disabled), success (confetti-free: stamp-style "You're live" toast and return to the triggering action), failure (caption box with the store's message and Retry), already subscribed (shows plan and "Manage in App Store").
Rules: see `docs/BUSINESS_LOGIC.md` §6.

## 7. Search (`Search`, modal)

Layout: paper search field (focused, keyboard up) + Cancel; well switch All | Flights | Airports | Centers; sections of result panels: code (Bangers), title, sub line, action chip (Follow violet tint, Listen cyan tint); footer with NEW? burst: "Airport missing? Request it. PDX has 1,284 votes."
Data: `GET /v1/search?q=`, debounced 200 ms; recent searches stored locally.
States: empty query (recent + popular), no results ("Nothing for "XYZ". Request it as an airport?"), offline.

## 8. Edition home: UK and India (`India`; UK identical with UK airports, GBP)

Layout: wordmark + edition label; caption box "Heads up… <country> law restricts receiving ATC radio, so there is no live <country> audio. You still get live traffic, airport maps and lessons."; "Live traffic" airport cards with aircraft-in-the-air counts; live map panel; "Learn ATC" lesson card with two balloons and a progress bar + Play lesson; bottom row of North American airports "on air" (JFK, YYZ, SFO).
Data: `GET /v1/feed/home?edition=UK|IN`, `GET /v1/lessons`, positions WS by bbox.
Interactions: airport card → map-only player (same as Player without audio sheet; sheet shows "Lessons for this airport" and "Listen to a North American airport"); lesson → Lesson player.

## 9. Logbook (`Logbook`)

Layout: back + "My logbook"; three stat panels (hours listened, days in a row, airports) with rolling digits; "Stamps · 7 of 24 collected" 3-column grid of stamps (locked ones faded with lock icon); "Recently heard" list.
Data: `GET /v1/me/logbook`.
Interactions: tap stamp → detail sheet (how to earn, date earned, share card image).
States: new user (all locked, "Listen for 5 minutes to start your streak").

## 10. Screens not drawn (build with the same components)

| Screen | Contents |
| --- | --- |
| Transcript log | Full-height sheet over the player: chronological balloons (ATC left with tower dot, pilots right with tag colour), sticky date dividers, tap to replay a line, filter by aircraft |
| Flight log | Same as transcript log, filtered to one aircraft across all feeds it used, with hand-off dividers ("Handed to SFO Tower") |
| Lesson player | Comic panels per step; each line plays TTS audio and reveals its balloon; "Your turn" lines ask the user to pick the correct readback from three choices; progress bar |
| Settings | Home airport, alerts (per airport, types, quiet hours, daily cap), audio (stop when leaving app, auto-camera, read transmissions aloud), captions text size, edition (read-only with explanation), Premium (plan, manage, restore), privacy (delete account, export data), About (attributions: OpenStreetMap, adsb.lol ODbL, fonts OFL) |
| Airport request | Search an airport, vote, see vote count and status (Requested, Planned, Live) |
| Event detail (from push) | Opens Replay at the event with the event title panel |
| Alert history | List of past alerts with type stickers |

# Live ATC radio app: teardown and replica PRD

Dec 10, 2026 · 

## Executive summary

We can build a product that matches ATC (Enhanced Radar's "ATC - Live Air Traffic Radio") feature for feature in the USA. We launch in four markets only: USA, Canada, UK and India. Canada gets live audio like the USA, subject to legal sign-off. In the UK and India, receiving ATC radio without a licence is an offence, so those editions stand on live ADS-B tracking, airport maps and Learn ATC, while we keep applying for audio licences through partners.

**What ATC is.** An iPhone/iPad app that fuses live airband audio, AI transcripts and live ADS-B aircraft positions on a custom dark airport map. The aircraft that is talking lights up. Tap a plane to follow it and the app retunes to whichever controller is working it. AI flags emergencies and funny moments as push alerts with instant replay. It is rated 4.7 from 4.8K US ratings, ranks around #86 in Travel, and covers 90+ US airports ([App Store](https://apps.apple.com/us/app/atc-live-air-traffic-radio/id6755132266)).

**Why people love it.** The map-plus-audio-plus-transcript fusion, the auto-highlight of who is talking, AutoSwitch when following a flight, fast replay, and polished visuals. Pilots' families, travellers with flight anxiety and student pilots are vocal fans.

**Why people hate it.** In the 80 US reviews we pulled, 35 are 1-star and nearly all of those are about the hard paywall: no free tier, a long animated onboarding and survey before the price appears, a trial only on the $89.99/yr plan, a $5.99/week plan that costs over $300/yr, and surprise renewals. The second theme is coverage: approach/tower only, so a followed flight goes silent en route, and nothing outside North America.

**What our replica must do differently.**

1. Freemium, not a hard wall: free live listening at a few airports with delay, paid for transcripts, replay, alerts and follow-flight.
2. Skippable 3-screen onboarding; price shown up front; trial on monthly and annual; a cheap "this flight" pass.
3. Gate-to-gate following: add en-route (ARTCC/ACC) feeds and an honest "no coverage on this leg" state instead of silence.
4. A visible search button, a background-audio toggle, and a map that never loses the followed aircraft.
5. Markets: USA and Canada = full product with live audio on our own receiver network. UK and India = ADS-B tracking, airport maps, Learn ATC with synthetic audio, and listening to US airports; live local audio only if Ofcom (UK) or AAI and DoT WPC (India) grant a licence through a partner.

We have not run the app or its binary: the App Store build is encrypted and was not available here. Screens, flows and motion below come from the 7 App Store screenshots, the release notes, press and reviews, and are marked as inferred where we could not observe them.

## Teardown: the product as it ships

ATC is a consumer front-end for an enterprise AI company: Enhanced Radar sells ATC transcription to airlines and airports, and the app is its showcase and data flywheel.

| Attribute | Value | Source |
| --- | --- | --- |
| App | ATC - Live Air Traffic Radio, v1.21, iPhone + iPad (iPad/"Duo" since Dec 2026) | [App Store](https://apps.apple.com/us/app/atc-live-air-traffic-radio/id6755132266) |
| Publisher | Enhanced Radar Corporation (YC; backed by United Airlines Ventures; $12M raised) | [Enhanced Radar](https://enhancedradar.com/), [FLYING](https://www.flyingmag.com/united-airlines-startup-enhanced-radar/) |
| Rating / rank | 4.7 from 4.8K ratings; #86 Travel (US) | App Store |
| Platform | iOS/iPadOS 18+, 199.6 MB, English only, age 9+ (infrequent profanity) | App Store |
| Coverage | 90+ US airports, plus ARTCC centers searchable since v1.19; a few in Canada (CYYC); new airports weekly; in-app "request an airport" | App Store |
| Audio | 2,000+ US feeds; "lowest broadcast delay in the industry" | App Store |
| AI | Y4 aviation model (Feb 2026), >98% word accuracy across 70 US airports, speaker roles and aircraft association; Y4-small runs in the app; \~1M transmissions transcribed a day | [Y4](https://enhancedradar.com/y4), [FLYING](https://www.flyingmag.com/atc-app-alerted-el-paso-shutdown/) |
| Business model | Hard paywall after onboarding. 7-day trial on annual only | App Store reviews |
| Prices (US) | Weekly $4.99 / $5.99; Annual $69.99 / $89.99 / $99.99; Lifetime $299.99; gift cards; win-back offer \~$50/yr on cancel | App Store IAP list, reviews |
| Privacy label | Tracks usage data across apps; precise location for personalisation; user/device IDs, crash and performance data | App Store |
| Growth | Viral TikTok/X clips of real emergencies; Instagram ads; press (CNN, NYT, CBS, Bloomberg logos in screenshots); Discord community broke the El Paso TFR story before media | [FLYING](https://www.flyingmag.com/atc-app-alerted-el-paso-shutdown/) |
| Sister products | Enhanced Radar API (transcripts $0.03 each, audio clips from $0.02, events, PIREPs); ATC.fm (ambient ATC for sleep/study) | [API](https://enhancedradar.com/api) |

### Release history that shows the product's evolution

| Version | Date | What shipped |
| --- | --- | --- |
| iPad + Duo | Dec 2026 | iPad and iPhone Duo layouts |
| 1.21 | Dec 2026 | Follow aircraft in replay mode |
| 1.19 | Nov 10 | Redesigned map controls; better "who's talking"; ARTCC search; pin multiple airports to For You; synced replay; video feature tour; lifetime plan and gift cards |
| 1.18 | Nov 6 | View counts on events ("social proof"); share a channel at a timestamp; Top Replays; pull-down search |
| 1.13–1.15 | Aug–Sep | \~20 new airports (DFW, AUS, HOU, SBA, SMO…) |
| 1.11 | Jun 12 | Pull-to-search; follow from search; disable auto map moves; cross-device subscription; fix audio playing in car infotainment |
| 1.10 | May 24 | Explore mode: AutoSwitch, one-line flight summaries, flight info, per-aircraft transcript history; airport summaries every 15 min |
| 1.9 | Apr 5 | Realistic aircraft icons, airline logos on labels, smoother camera |
| 1.7 | Feb 22 | Home feed with busy airports and a "Banter" section; share events |

## Feature inventory

ATC has 18 user-facing features; the five that carry the product are live audio, the talking-aircraft highlight, AI transcripts, AutoSwitch follow, and alerts with replay.

| Feature | How it behaves | Evidence |
| --- | --- | --- |
| Live audio by airport | Pick an airport, then swipe between its channels (Delivery, Ground, Tower, Approach/Departure, ATIS, Center). Audio continues in background | Store text; review on background audio |
| AI transcript overlay | Karaoke-style captions over the bottom of the map: older lines dim grey, the current line bright white, words appear as spoken | Screenshots 1, 2, 8 |
| Talking-aircraft highlight | The aircraft transmitting gets a glow/halo and the camera eases to it; "transmitting" vs "receiving" states on the map | Store text; v1.19 notes |
| Custom airport map | Dark navy base, green infield, runway markings, taxiway centerlines in amber, hold-short bars, taxiway letters, 3D buildings and control tower, 2D/3D toggle | Screenshots 4, 5 |
| Aircraft rendering | Top-down 3D aircraft models scaled by type; callsign chips with airline logo; magenta trail behind the selected aircraft | Screenshots 1, 2, 8 |
| Weather effects | Live and historical weather drawn on the map | Store text |
| Follow aircraft (Explore mode) | Tap a plane: a purple card shows callsign, type, route, speed and altitude sparklines, last-heard summary and a "Following" pill | Screenshot 8; v1.10 |
| AutoSwitch | While following, the app retunes when the flight is handed to a new controller | v1.10 notes |
| Flight summary | One-sentence AI summary of what the pilots and controllers last said, with "32s ago" | Screenshot 8 |
| Search | Hidden pull-down on the feed; finds airports, ARTCCs, callsigns, tail numbers, flight numbers | v1.11, v1.18, FLYING |
| Instant replay / time travel | Yellow player bar with channel name, date-time picker, and a scrubbable timeline where colour blocks mark transmissions | Screenshots 1, 3 |
| Download / save / share | Save clips; share an event or a channel at a timestamp; deep links open in-app or the store | Screenshot 3; v1.7, v1.18 |
| Instant alerts | AI-detected emergencies (bird strike, fuel leak, engine fire, TFRs) as push notifications quoting the transmission | Screenshot 4; Store text |
| Home feed | Chips "New" and "Near Me", a For You row of giant airport codes, event cards with map thumbnail, airport tag and age; Banter and Top Replays sections; view counts | Screenshot 4; v1.7, v1.18 |
| Pin airports | Pin several airports to For You | v1.19 |
| Airport live summaries | Busy/interesting airports highlighted, refreshed every 15 minutes | v1.10 |
| Request coverage | In-app airport request; team replies personally | Reviews |
| Subscription centre | Plans, lifetime, gift-card redemption, switch plan, win-back offer | v1.19; reviews |

## Screens and information architecture

The app has no tab bar: it is one feed that opens into one full-screen map player, with search pulled down from the feed and settings behind a gear. Screen list below is reconstructed from the screenshots and notes.

| # | Screen | Layout (top to bottom) | Seen in |
| --- | --- | --- | --- |
| S1 | Splash and onboarding tour | Animated plane, live sample radio call, "why are you here" and experience-level survey, notification and location prompts, then paywall. Reviewers say it runs several minutes | Reviews |
| S2 | Paywall | Plan cards (weekly, annual with 7-day trial), no close button; win-back offer after cancel | Reviews |
| S3 | Home feed | Status bar; chips New (with red dot) and Near Me; gear top-right. "FOR YOU" label, horizontal row of huge bold airport codes with city below. Event cards: rounded map thumbnail with trail, yellow airport tag, age, bold headline. Lower: Busy now, Banter, Top Replays | Screenshot 4 |
| S4 | Search (pull-down) | Field plus results grouped: Airports, Centers, Flights | Release notes |
| S5 | Live player | Full-bleed map; red LIVE pill top-centre; caption stack bottom third; yellow channel bar at the bottom (e.g. "SFO Tower 120.5"), swipe to change channel | Screenshots 2, 8 |
| S6 | Follow card | Purple sheet above channel bar: airline logo, callsign big, type, "Following" pill; route, speed and altitude with sparklines; last summary | Screenshot 8 |
| S7 | Replay player | Event banner at top with title and Exit Playback; yellow bar becomes transport: play, date-time chip with edit pencil, download icon, scrubbable timeline | Screenshots 1, 3 |
| S8 | 3D view | Tilted camera, 3D terminal and tower | Screenshots 5, 6 |
| S9 | Flight log (from search) | Chat-style transcript list for one flight, no map. Reviewers say speaker attribution is often wrong here | Reviews |
| S10 | Settings and subscription | Plans, gift card, notifications, auto map moves toggle | Release notes |
| S11 | Request airport | Simple form | Reviews |

Navigation: Feed → tap airport code or event → Player (live or replay) → tap aircraft → Follow card. Back returns to the feed. Pull down on feed → Search → result opens Player focused on that airport or flight.

## Core user flows (proposed)

```mermaid
flowchart LR
  Install --> Intro["Intro (skippable)"] --> Coverage["Coverage near you"] --> Feed["Home feed (free live audio)"]
  Feed -->|event or push alert| Replay["Event replay"] --> Share["Share or save clip"]
  Feed -->|tap airport| Player["Live player"]
  Feed -->|search button| Search --> Player
  Player -->|tap a plane| Follow["Follow aircraft"] --> AutoSwitch["AutoSwitch on each hand-off"]
  Follow -->|free user taps premium| Paywall["Paywall (closable, returns to screen)"]
```

A new user reaches free live audio in three steps and sees coverage before any price. The paywall sits at the bottom of the flow, reached only by tapping a premium feature (follow, transcripts, replay beyond the free allowance), and it always closes back to where the user was. ATC's current flow is the reverse: tour, survey, sample call, then a paywall with no exit.

## Visual language, motion and the immersive feel (superseded by docs/DESIGN_SYSTEM.md)

The immersion comes from three things happening at once: you hear a voice, you read it as it is spoken, and the plane that spoke glows and the camera drifts to it. Everything else is restraint.

### Observed palette and type (from screenshots)

| Token | Value (approx.) | Use |
| --- | --- | --- |
| Night base | #1B2236 to #22304A navy | Map water and tarmac background |
| Infield | #3E6B57 muted green | Grass between runways |
| Runway | #2A2F3E with white markings | Runways and aprons |
| Taxi line | #E0B84A amber | Taxiway centrelines, hold-short bars |
| Brand yellow | #F5B731 | Channel bar, airport tags, app icon |
| Follow purple | #5B55E6 | Following card and pill |
| Trail magenta | #C23BE0 fading to transparent | Selected aircraft path |
| Live red | #E8452C | LIVE pill, marketing backgrounds |
| Text | White 100% current line, white 45% previous lines | Captions |
| Type | Heavy condensed grotesk for airport codes and headlines; SF Pro for UI | Feed, cards |

### Motion (inferred from screenshots and release notes; not observed frame by frame)

- **Speaker focus:** on each new transmission the camera eases (about 600–900 ms, ease-in-out) to frame the speaking aircraft; a soft pulsing halo (2 rings, \~1.2 s loop) sits under it while it transmits.
- **Captions:** words fade and rise in (about 120 ms each) in time with audio; on the next transmission the block scrolls up and the old line dims to 45%.
- **Aircraft:** positions interpolated between ADS-B fixes at 60 fps with heading smoothing, so planes glide rather than jump; trail draws behind with alpha falloff.
- **Live pill:** gentle opacity breathing.
- **Timeline:** transmissions appear as coloured capsules; scrubbing snaps the map and transcript to that moment.
- **Sheets:** follow card springs up from the channel bar; channel change is a horizontal swipe with a light haptic.
- **Feed:** pull-to-search with rubber-band; event cards autoplay a muted map loop of the incident.
- **3D:** camera tilts from top-down to \~55° when switching to 3D, buildings extrude up.

### Rules our version keeps

1. One accent per state: yellow = channel/audio, purple = following, red = live/alert.
2. Captions never cover the followed aircraft: the camera offsets its focus point upward by the caption height.
3. No chrome on the map beyond LIVE pill, captions and one bottom bar.
4. Every control the reviews called hidden (search, map pan) gets a visible affordance.

## System architecture (inferred for ATC, proposed for us)

```mermaid
flowchart TB
  subgraph Capture["Capture, at each airport"]
    RX["Airband SDR receiver"] --> EDGE["Edge box: squelch, Opus, stream, ring buffer"]
    ADSBRX["ADS-B receiver 1090 MHz"] --> EDGE
  end
  subgraph Ingest["Ingest, cloud"]
    ING["Audio ingest + VAD"]; FUS["Position fusion (own + adsb.lol)"]; REL["Live relay LL-HLS (real-time + 60 s delayed)"]
  end
  subgraph Understand["Understanding (core IP)"]
    ASR["ASR"] --> PAR["Parser + speaker roles"] --> MAT["Aircraft matcher"]; PAR --> EVT["Event detector (rules then LLM, human review)"]
  end
  subgraph Serve
    BUS["Redpanda event stream"]; CLIP["Clip store + CDN"]; API["REST + WebSocket API, push"]
  end
  EDGE --> ING --> ASR
  EDGE --> FUS --> MAT
  ING --> REL --> Clients["iOS, Android, web share pages"]
  MAT --> BUS --> API --> Clients
  EVT --> BUS
  ING --> CLIP --> Clients
```

The understanding layer is where ATC's moat sits (its Y4 model) and where we must invest most: transcription alone is a commodity, but correct speaker roles and the callsign-to-aircraft match are what make the right plane light up. Live audio bypasses the AI path through the relay so listening is never delayed by transcription.

## Review analysis

Users love the experience and hate the deal: 38 of 42 critical US reviews mention price, paywall or the forced trial, while the praise centres on polish and the talking-aircraft highlight.

Sample: 80 unique US reviews (most recent, most helpful, most critical, most favourable; 42 rated 1–3, 38 rated 4–5), plus 10 UK and 5 India reviews, pulled 10 Dec 2026 through the App Store reviews API. The 1-star share in this sample is far above the 4.7 average because two of the four sorts favour extremes. Themes were tagged by keyword, so counts are approximate and a review can carry several.

### What users hate (42 reviews rated 1–3)

| Theme | Reviews | Typical complaint |
| --- | --- | --- |
| Price, hard paywall, forced trial | 38 | No way in without a card; trial only on annual; weekly plan is over $300/yr; charged after cancelling; win-back offer felt pushy |
| Coverage gaps | 10 | Home airport missing; flight goes silent for hours en route; "US only" discovered after subscribing (UK) |
| Usability | 9 | Search is an invisible pull-down; map needs a tap before it pans; tapping out loses your flight; captions hard to read over map |
| Onboarding length | 6 | "Five minutes of animations", a survey and a forced sample call before the price appears |
| Wrong speaker or controller | 3 | Flight log credits the pilot with the controller's words; stays on Approach after hand-off to Tower |

Also raised: no payment option beyond Apple; audio keeps playing after leaving the app with no off switch; narrow (non-full-width) layout in one update; pilot side often inaudible because receivers are near the tower.

### What users love (38 reviews rated 4–5)

| Theme | Reviews | Typical praise |
| --- | --- | --- |
| Polish and design | 17 | "Clean", "classy", animations and attention to detail |
| Highlights who is talking, follow and AutoSwitch | 14 | Plane is centred and lit up; frequency swaps for you |
| Map, audio and transcript together | 12 | "Much better than a map with random dots"; accurate subtitles |
| Replay and alerts | 7 | Rewind a day; first to know about incidents |
| Learning ATC | 7 | Student pilots use it to learn phraseology and taxiway names |
| Travel and family | 5 | Eases flight anxiety; hear a pilot spouse on frequency |

India storefront: a 4-star review asks for Asia and India channels; two 1-star reviews describe being trapped on the paywall with no close button. UK storefront: all 10 recent reviews are 1–2 stars, about price and US-only coverage.

### What we take from it

- The paywall design, not the price alone, drives the anger. Show value first, price early, and let people leave.
- Coverage is the second purchase blocker. Show coverage for the user's location before any paywall.
- Gate-to-gate following is the most-requested missing feature.
- Ask for a lower-commitment way to pay: monthly, a day/flight pass, regional pricing (GBP, INR).

## Feasibility and legal

The app itself is straightforward to build; the hard parts are the audio supply and the law, which differ sharply by country. This is research, not legal advice: each launch market needs review by a telecom lawyer before audio goes live.

### Audio supply: we must own it

LiveATC.net cannot be our source. Its terms limit use to personal, non-commercial listening and forbid dedicated desktop or mobile apps built around its streams ([LiveATC terms](https://www.liveatc.net/legal/)). Broadcastify has similar limits. Enhanced Radar built its own receiver network and so must we: an SDR receiver (RTL-SDR or Airspy) per airport on a roof near the field, feeding an edge box that streams to our cloud. Receivers near the tower hear controllers well and pilots poorly, which is a top complaint; place a second receiver under the approach path at busy airports.

### Aircraft positions

| Source | Commercial use | Notes | Source page |
| --- | --- | --- | --- |
| adsb.lol | Allowed (ODbL: attribution and share-alike) | Free keys up to 7,200 requests/day for feeders; readsb JSON; coverage follows contributors | [AvioADSB comparison](https://avioadsb.org/docs/blog/2026-11-26-free-adsb-api-comparison) |
| Own ADS-B receivers | Allowed | Same SDR site as audio can decode 1090 MHz; best for airport ground traffic | — |
| ADS-B Exchange Enterprise | Paid licence, quote only | 500 ms updates, gRPC stream | [SkyLink on ADSBx](https://skylinkapi.com/blog/ads-b-exchange-api-pricing-commercial-use-alternatives/) |
| OpenSky, airplanes.live, adsb.fi | Non-commercial only | Prototype only | [AvioADSB comparison](https://avioadsb.org/docs/blog/2026-11-26-free-adsb-api-comparison) |
| Enhanced Radar API | Paid | Transcripts $0.03, audio from $0.02; North America only. A shortcut for US launch, but it is the competitor | [Enhanced Radar API](https://enhancedradar.com/api) |

### USA

Listening is lawful and LiveATC, Broadcastify and ATC all operate openly. The open question is 47 U.S.C. §605, which bars divulging intercepted radio communications without the sender's authorisation, and an FCC ruling that applies it to FAA air-ground traffic for its own licensees ([47 USC 605](https://uscode.house.gov/us/usc/119-136/t47/s605/), [FCC](https://www.fcc.gov/document/unauthorized-broadcast-federal-aviation-administration-communications)). Counsel should confirm our model matches how the incumbents operate. Verdict: go, with legal sign-off.

### India

Receiving ATC transmissions without a government licence is treated as illegal under the Indian Wireless Telegraphy Act 1933 and Telegraph Act. In 2010 two British plane spotters were charged in Delhi under the Telegraph Act for recording pilot-ATC conversations ([The Hindu](https://www.thehindu.com/news/national/Plane-spotters-booked-under-Telegraph-Act/article16816018.ece)). LiveATC lists no Indian feeds in its Asia index ([LiveATC Asia](https://www.liveatc.net/feedindex.php?type=international-as)), and Indian enthusiasts on Reddit say they cannot find one even paid. Verdict: no live Indian audio at launch.

What the India edition can do lawfully: live ADS-B traffic (from aggregators with commercial terms), airport maps for the top 30 Indian airports, delays and boards, a "Learn ATC" mode with synthetic voices reading realistic Indian-accent phraseology (DGCA/ICAO standard), US live audio for Indian users, and a formal approach to AAI and DoT WPC for a licensed pilot programme (for example with a flying school or airport).

### UK

The UK restricts listening itself: Ofcom's position, quoted in the LiveATC FAQ, is that it is an offence to listen to radio services other than general broadcasts unless authorised ([LiveATC FAQ](https://www.liveatc.net/faq/)). Verdict: same model as India. The UK edition launches with live ADS-B traffic, maps of the top UK airports, Learn ATC with synthetic UK-style phraseology, and US live audio. Live UK audio waits for authorisation, pursued through a partner such as an airport, flying school or NATS-linked training body.

### Markets in scope

| Market | Live local ATC audio | ADS-B map | Airport maps | Learn ATC | US live audio | Licence work |
| --- | --- | --- | --- | --- | --- | --- |
| USA | Yes, own receivers | Yes | Yes | Yes | Yes | Legal sign-off on §605 |
| UK | No, until authorised | Yes | Yes | Yes | Yes | Apply via Ofcom with a partner |
| India | No, until licensed | Yes | Yes | Yes | Yes | Apply via AAI and DoT WPC with a partner |
| Canada | Yes, own receivers, after legal sign-off | Yes | Yes | Yes | Yes | Radiocommunication Act s.9 review; NAV CANADA consent |

No other countries are in scope. Canada: listening is allowed, but section 9(2) of the Radiocommunication Act bars intercepting and divulging radiocommunication without the originator's permission (\[Radiocommunication Act s.9\](https://laws-lois.justice.gc.ca/eng/acts/R-2/section-9.html)). Counsel should confirm our model, and we ask NAV CANADA for consent; until then Canada runs as the UK and India editions do.

## PRD: our live ATC app

Build one app, at full parity with ATC in the USA, with a fair freemium model and gate-to-gate following, plus UK and India editions built on what is lawful there: live ADS-B traffic, airport maps and Learn ATC. An AI coding agent builds it, so this PRD states what must be true when it is done, not a schedule. Working name is TBD; the brand, logo and app name must be our own, not ATC's.

### Goals and success metrics

| Goal | Metric | Target |
| --- | --- | --- |
| Hook new users fast | Time from install to first live audio (US) or first live map (UK, India) | Under 30 s; onboarding skippable |
| Earn trust | App Store rating; share of 1-star reviews about billing | 4.6+; under 10% |
| Convert fairly | Free to paid conversion | 4–6% of monthly actives |
| Retain | Day-30 retention of payers | 60%+ |
| Coverage | US airports with live audio; US ARTCCs | 100 airports; all 20 ARTCCs |
| Coverage | UK and India airports with detailed maps | Top 20 UK, top 30 India |
| Speed | Audio delay air-to-ear (US) | p50 under 3 s, p95 under 6 s |

### Personas

1. **Avgeek listener** (core payer): listens for hours, wants alerts, banter, replays.
2. **Student pilot**: learns phraseology and airport layouts; wants glossary and slow replay.
3. **Traveller or pilot's family**: follows one flight today; wants a cheap pass and gate-to-gate audio.
4. **Aviation worker** (ramp, dispatch): watches the home airport during a shift.
5. UK or **India enthusiast**: wants local traffic, airport maps and learning, and listens to US airports.

### Scope by market

| Market | Ships with | Not included |
| --- | --- | --- |
| USA | Everything in this PRD: live audio, transcripts, talking-aircraft highlight, follow + AutoSwitch, replay, alerts, search, feed, Learn ATC, iOS and Android | — |
| UK | ADS-B map and follow (without audio), top 20 airport maps, boards and delays, Learn ATC with synthetic UK phraseology, US live audio, GBP pricing | Live UK ATC audio until Ofcom authorises it through a partner |
| India | ADS-B map and follow (without audio), top 30 airport maps, boards and delays, Learn ATC with synthetic Indian-English phraseology, US live audio, INR pricing | Live Indian ATC audio until AAI and DoT WPC license it through a partner |
| Canada | The full US product at the top 15 Canadian airports and the Toronto, Montreal and Vancouver ACCs, CAD pricing, English and French UI | Live audio until legal sign-off; runs as the UK edition until then |

The app detects the store region and shows the matching edition; a user can still open US airports from any region.

### Build order for the agent

1. Data foundation: ADS-B ingest, airport map data and the facility map, so the map works in all three markets.
2. US audio path: receiver ingest, live relay, transcription and aircraft matching.
3. The app: feed, player, follow, replay, search, paywall, then alerts.
4. UK and India editions: region gating, local maps, Learn ATC, local pricing.
5. Hardening: the non-functional targets below, analytics, App Store review.

### Functional requirements

**Onboarding and paywall**

- FR-1 Three swipeable intro cards (Listen, See, Replay) with Skip on every card; total under 20 s.
- FR-2 Ask location once to suggest nearest covered airport; app works fully without it (manual pick).
- FR-3 Show coverage near the user before any price. If nothing is near, say so plainly.
- FR-4 Free tier: live audio at any airport with a 60 s delay and no transcripts, or real-time at one "home" airport. Paywall appears only when a premium feature is tapped, always with a close button.
- FR-5 Plans: monthly, annual (7-day trial), 24-hour flight pass, regional pricing. Show trial end date and send a reminder 2 days before renewal.

**Home feed**

- FR-6 Chips: Live now, Near me, Alerts (red dot when unread); visible search button top-left, gear top-right.
- FR-7 For You row of pinned airports as large codes with live pulse and listener count.
- FR-8 Event cards: looping map thumbnail, airport tag, age, headline, view count. Sections: Happening now, Banter, Top replays.
- FR-9 Pull-down also opens search (kept for ATC users).

**Search**

- FR-10 One field for airport (IATA/ICAO/city), ARTCC, callsign, flight number, tail number. Results open the player on that airport, or on the flight with follow on.

**Live player**

- FR-11 Full-screen map; LIVE pill; caption stack; bottom channel bar with facility, name and frequency; swipe or tap to switch channel; "All" mixes channels of the airport.
- FR-12 Map gestures work on first touch (pan, pinch, rotate, tilt). A recenter button appears when the user drifts away.
- FR-13 Talking-aircraft highlight: halo on the transmitting aircraft; transmitting vs receiving state; camera eases to it unless the user has panned in the last 10 s or turned auto-camera off.
- FR-14 Captions: word-by-word reveal; speaker tag (ATC or callsign); tap a line to replay it; text size setting; contrast scrim behind captions.
- FR-15 Background audio with lock-screen controls; setting to stop audio when the app leaves the foreground; never auto-play over CarPlay or Bluetooth car systems unless started there.

**Follow aircraft**

- FR-16 Tap an aircraft: follow card with callsign, airline, type, origin→destination, speed and altitude sparklines, last AI summary, Following toggle.
- FR-17 AutoSwitch retunes to the controlling facility (logic below). A toast names each hand-off: "Handed to NorCal Approach 135.65".
- FR-18 Followed aircraft stays tracked when the user taps elsewhere; a chip at top returns to it.
- FR-19 Gaps are honest: "No coverage on this sector, we'll rejoin at Oakland Center" with an ETA, instead of silence.
- FR-20 Per-flight transcript log, correctly attributed, each line playable and jumpable to the map moment.

**Replay**

- FR-21 Timeline with transmission capsules coloured by speaker; scrub, ±15 s, 0.75x/1x/1.5x speed; date-time picker. 24 h free-to-paid, 30-day archive on annual.
- FR-22 Map, aircraft and captions stay in sync while scrubbing; follow works in replay.
- FR-23 Save, download (audio or captioned MP4 for social), share link to a channel at a timestamp.

**Alerts**

- FR-24 Push for detected events: emergency (Mayday, Pan-Pan, squawk 7500/7600/7700), go-around, runway incursion, bird strike, medical, diversion, TFR, laser strike; plus Banter.
- FR-25 Per-airport and per-type alert settings, quiet hours, max alerts per day.
- FR-26 Event page: title, AI summary, involved aircraft, replay opened at the event, view count, share.

**Learn ATC (all markets; core of the UK and India editions)**

- FR-27 Glossary tapped from any caption word (e.g. "hold short", "squawk").
- FR-28 Lessons by phase of flight with real US clips, or synthetic clips where live audio is not lawful; quiz mode.

**Other**

- FR-29 Pin airports; request coverage with vote count and status.
- FR-30 Account optional; subscription restores across devices; sign in with Apple/Google.

### Business logic

**Speaker and aircraft attribution**

1. VAD splits the channel into transmissions; each gets start and end time and the frequency.
2. ASR (aviation-tuned Whisper-class model, fine-tuned on our own labelled clips) produces words with timestamps.
3. A parser extracts callsigns spoken ("United twenty-two zero nine" → UAL2209), runways, headings, altitudes.
4. Speaker role: controller transmissions start with the callsign addressed; pilot readbacks end with it. A small classifier plus voice-embedding clustering per frequency (the controller voice stays constant for a shift) labels ATC vs pilot.
5. Match the callsign to ADS-B: same callsign within the facility's area, scored by distance and by state (on ground for Ground frequency, on approach for Tower). If two candidates score close, show no highlight rather than a wrong one.

**AutoSwitch**

1. For the followed aircraft, predict the controlling facility from its position, altitude, phase (taxi, takeoff, climb, cruise, descent, final) and a facility map: airport surface → Ground; runway and inside \~5 nm, below \~2,500 ft AGL → Tower; terminal airspace polygons → Approach/Departure; otherwise ARTCC sector by altitude band.
2. Confirm with speech: a "contact \[facility\] \[frequency\]" instruction to that callsign switches immediately to the named frequency if we receive it.
3. If we hear the callsign on another channel we carry, switch there.
4. Never switch away during a transmission; hold 2 s after it ends.
5. Show the gap state (FR-19) when no carried frequency fits.

**Event detection**

Rules first (keywords, squawk codes from ADS-B, go-around from vertical profile), then an LLM classifier on the transcript window confirms and writes the title and summary. A human review queue checks high-severity events before push until precision is proven. Severity sets push eligibility; Banter is picked by an LLM humour score plus listener replays.

**Feed ranking**

Score = recency decay × (severity weight + log(views)) × proximity boost for pinned or nearby airports. Airport "busy now" uses transmissions per 15 min versus that airport's normal for the hour.

**Privacy filters**

Drop or bleep non-aviation content picked up by mistake; honour FAA LADD and owner block lists in labels; never show a private aircraft owner's identity.

### Monetisation (proposed)

| Tier | USA | Canada | UK | India | Includes |
| --- | --- | --- | --- | --- | --- |
| Free | $0 | C$0 | £0 | ₹0 | USA and Canada: live audio with 60 s delay, real-time at one home airport, 3 replays/day. UK and India: live map, airport maps, first Learn ATC lessons |
| Flight pass | $1.99 for 24 h | C$2.79 | £1.49 | ₹49 | Everything premium for one day |
| Premium monthly | $6.99 | C$9.49 | £4.99 | ₹199 | Real-time North American audio, transcripts, follow + AutoSwitch, replay, alerts, downloads, all Learn ATC lessons |
| Premium annual | $49.99 with 7-day trial | C$69.99 with 7-day trial | £39.99 with 7-day trial | ₹1,499 with 7-day trial | Same, plus 30-day archive |
| Student | 50% off annual | 50% off | 50% off | 50% off | Verified student pilots |

Add a lifetime plan only after churn data exists. No weekly plan.

### Non-functional requirements

- Audio delay p50 under 3 s; transcript text visible within 1.5 s of transmission end.
- Map at 60 fps with 300 aircraft on iPhone 12 or newer; cold start under 2 s.
- Feed availability 99.9%; a receiver outage shows "Feed offline" within 60 s.
- Battery: under 8% per hour with screen on, under 3% per hour audio-only in background.
- Accessibility: VoiceOver on all controls, Dynamic Type for captions, captions as an accessibility feature.
- Security: no personal data in URLs; analytics opt-in where required; PIPEDA for Canadian users; UK GDPR for UK users; DPDP Act for India users.

### Tech stack (recommended)

Clients: SwiftUI + Metal-backed map (or MapLibre Native with custom style) on iOS; Kotlin + Compose with MapLibre on Android. Audio over low-latency HLS or WebRTC. Backend: Go or Rust ingest, Kafka/Redpanda for transmission events, GPU workers for ASR, Postgres + Redis, object storage for clips, CDN. Airport maps built from OpenStreetMap aeroway data plus FAA airport diagrams, styled in-house. See the architecture diagram.

The full service design, data model, API, failure handling and SLOs are in Backend design.

### Analytics events

install, onboarding\_skip, coverage\_shown, first\_audio, channel\_switch, aircraft\_tap, follow\_start, autoswitch, gap\_shown, replay\_open, alert\_open, share, paywall\_view, trial\_start, purchase, cancel.

### Risks

| Risk | Impact | Mitigation |
| --- | --- | --- |
| Legal challenge to rebroadcasting (US §605) | Service shutdown in a market | Counsel per market before launch; follow incumbents' model; takedown process |
| UK or India licence refused | No live Indian audio | UK and India editions stand on ADS-B, maps and Learn ATC; keep applying through partners |
| Receiver network cost and upkeep | Coverage gaps, outages | Host partners (flying clubs, FBOs), remote health monitoring, spare kits |
| ASR errors and wrong attribution | Trust loss, wrong highlights | Confidence thresholds; show nothing when unsure; human-labelled training loop |
| Incumbent advantage (Y4, 90+ airports, brand) | Slow growth | Win on fair pricing, gate-to-gate, Android, and UK and India editions |
| App Store rejection for subscription UX | Launch delay | Follow guideline 3.1.2: clear terms, close button, trial disclosure |

### Open questions

- Final product name and brand.
- Build vs license transcripts for the US launch (Enhanced Radar API is a competitor).
- Which Indian partner (airport, flying school, AAI) to approach first for a licensed pilot.
- Which UK partner to approach for Ofcom authorisation.

## Sources and method

Pages opened on 10 Dec 2026. The app binary was not analysed: App Store builds are encrypted and none was available, so nothing here comes from decompilation, network capture or hands-on use.

- [ATC - Live Air Traffic Radio, App Store listing](https://apps.apple.com/us/app/atc-live-air-traffic-radio/id6755132266): description, version history, IAP prices, privacy label, 7 screenshots
- App Store reviews API via Firecrawl Alexandria: 80 US, 10 UK, 5 India reviews
- [Enhanced Radar](https://enhancedradar.com/), [Y4 model](https://enhancedradar.com/y4), [Enhanced Radar API](https://enhancedradar.com/api)
- [FLYING: ATC app alerted users to El Paso TFR](https://www.flyingmag.com/atc-app-alerted-el-paso-shutdown/)
- [FLYING: United Airlines Ventures backs Enhanced Radar](https://www.flyingmag.com/united-airlines-startup-enhanced-radar/)
- [atc.com](https://atc.com/)
- [LiveATC terms of use](https://www.liveatc.net/legal/), [LiveATC Asia feeds](https://www.liveatc.net/feedindex.php?type=international-as), [LiveATC FAQ](https://www.liveatc.net/faq/)
- [47 U.S.C. §605](https://uscode.house.gov/us/usc/119-136/t47/s605/), [FCC on FAA communications](https://www.fcc.gov/document/unauthorized-broadcast-federal-aviation-administration-communications)
- [The Hindu: plane-spotters booked under Telegraph Act](https://www.thehindu.com/news/national/Plane-spotters-booked-under-Telegraph-Act/article16816018.ece)
- [Quora: why receiving ATC is illegal in India](https://www.quora.com/Why-is-it-illegal-to-hear-only-receive-ATC-transmission-in-India) (community answer, not authoritative)
- [AvioADSB: free ADS-B API comparison](https://avioadsb.org/docs/blog/2026-11-26-free-adsb-api-comparison), [SkyLink: ADS-B Exchange pricing](https://skylinkapi.com/blog/ads-b-exchange-api-pricing-commercial-use-alternatives/)

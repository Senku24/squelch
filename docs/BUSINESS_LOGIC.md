# Business logic

Algorithms and rules, with pseudocode. Thresholds are starting values: put each in config (`flags` table or service config) so they can be tuned without a deploy.

## 1. Speaker role and aircraft attribution

Goal: for each transmission, say who spoke (ATC or pilot), which aircraft it concerns, and whether we are sure enough to highlight it. **Never show a wrong highlight.**

### 1.1 Callsign extraction

- Normalise ASR text: spoken numbers to digits ("two two zero nine" → 2209, "niner" → 9, "tree" → 3, "fife" → 5), phonetic alphabet to letters for tails ("November four six seven Mike Whiskey" → N467MW).
- Airline telephony table (`data/telephony.csv`: telephony, ICAO, IATA), e.g. United → UAL, Speedbird → BAW, Air India → AIC, Air Canada → ACA, Jazz → JZA, Southwest → SWA, SkyWest → SKW, Delta → DAL.
- Patterns: `<telephony> <digits>[<letter>]`, `N<1-5 alnum>` (US tails), `C-F/C-G` + letters (Canada), "heavy"/"super" suffix dropped from the callsign but kept as a flag.
- Output: list of `{callsign, span, confidence}`.

### 1.2 Speaker role

Features:
- Position of the callsign: controller transmissions usually **start** with the addressed callsign ("United 2209, runway 28L cleared to land"); pilot readbacks usually **end** with their own ("cleared to land 28L, United 2209").
- Phrase cues: controller verbs (cleared, contact, turn, descend, hold short, taxi via, wind), pilot cues (with you, request, ready, roger, wilco, unable).
- Voice: per-feed speaker embedding clustering; the controller's voice dominates a feed during a shift. Cache embeddings per feed for 8 h.

```
role_score = 0.45*position_feature + 0.30*phrase_feature + 0.25*voice_feature   # each in [-1, 1], + = ATC
speaker_role = 'atc' if role_score > 0.2 else 'pilot' if role_score < -0.2 else 'unknown'
```

### 1.3 Aircraft match

```
function attribute(tx, transcript):
    callsigns = transcript.callsigns
    if callsigns is empty: return null
    facility = tx.feed.facility
    window = [tx.start_ts - 5s, tx.end_ts + 2s]
    candidates = positions within facility.radius_nm (Tower 15, Ground 5, Approach 60, Center sector polygon)
                 seen during window
    for c in candidates:
        s = 0
        s += 0.60 if c.callsign == best_callsign exactly
        s += 0.40 * fuzzy(c.callsign, best_callsign)  if not exact   # Jaro-Winkler on normalised string
        s += 0.15 if phase_matches(feed.kind, c.phase)                # Ground↔taxi, Tower↔takeoff/landing/final, Approach↔climb/descent
        s += 0.10 if c.squawk_changed_recently and transcript mentions "squawk"
        s += 0.15 if transcript mentions runway R and c is aligned with R (track within 20°) and phase in (final, takeoff)
        c.score = clamp(s, 0, 1)
    best, second = top two by score
    if best.score >= ATTR_MIN (0.75) and best.score - second.score >= ATTR_MARGIN (0.20):
        return {icao24: best.icao24, score: best.score}
    return {icao24: null, score: best.score}
```

Pilot transmissions with no callsign (e.g. "say again") inherit the aircraft of the previous ATC transmission on the same feed **only** if it was within 6 s and addressed exactly one aircraft.

The WebSocket `highlight` event carries `icao24` or `null`. Clients show halo rings and anchor the balloon only when non-null; otherwise the balloon anchors to the tower icon (ATC) or floats at the bottom of the map (unknown pilot).

## 2. Follow and AutoSwitch

Goal: while a user follows aircraft A, keep the player tuned to the frequency controlling A.

### 2.1 Facility prediction

```
function controlling_facility(A, now):
    p = latest fused position of A
    if p.on_ground:
        if p in airport.surface_polygon:
            return airport.Ground  (or Ramp/Clearance if before taxi and feed exists)
    if p within 5 nm of airport and p.agl < 2500 ft and phase in (takeoff, final, landing):
        return airport.Tower
    if p inside an approach/departure polygon (TRACON) whose altitude band contains p.alt:
        return that TRACON sector frequency
    return ARTCC sector whose polygon and altitude band contain p
```

### 2.2 Speech confirmation (overrides prediction)

- Parse controller instructions addressed to A: "contact <facility> <freq>", "monitor tower <freq>", "frequency change approved".
- If the named frequency is carried by one of our feeds → switch to it as soon as the current transmission ends.
- If we hear A's callsign on another carried feed within 30 s after a handoff → switch there.

### 2.3 Switching rules

1. Never switch during a transmission on the current feed; wait until 2 s after it ends.
2. Hysteresis: a prediction must hold for 3 consecutive position updates before switching, unless confirmed by speech.
3. Emit `follow` WebSocket message `{icao24, feed_id, reason: 'handoff_heard' | 'predicted' | 'heard_elsewhere', confidence}` and a client toast "Meanwhile… <from> handed <callsign> to <to>".
4. **Gap state:** if the controlling facility has no carried feed, emit `{state: 'gap', next_feed_id, eta_seconds}`. The client shows "No coverage on this leg. We'll pick it up at <facility> in about <n> min" and keeps the map live. Never leave silent audio without explanation.

## 3. Event detection

### 3.1 Rules (candidates)

| Type | Trigger | Severity |
| --- | --- | --- |
| `emergency` | Transcript contains "mayday" or "pan pan", or squawk 7700 | high |
| `hijack` | Squawk 7500 (publish only after review; never auto-push) | high |
| `radio_failure` | Squawk 7600 | medium |
| `go_around` | "going around"/"go around" in transcript, or vertical profile: descending below 1,000 ft AGL on final then climbing > 500 ft within 60 s | medium |
| `bird_strike` | "bird strike", "birds", "flock" near "engine" | high |
| `runway_incursion` | "stop stop stop", "cancel takeoff clearance", "hold position" with two aircraft on the same runway | high |
| `medical` | "medical emergency", "passenger", "paramedics" | medium |
| `diversion` | "divert", "diverting", destination change in ADS-B | medium |
| `tfr` | Controller mentions TFR/airspace closed, or FAA TFR feed new entry near a covered airport | medium |
| `laser` | "laser" | medium |
| `banter` | LLM humour score ≥ 0.8 on non-operational chatter, no slurs, no personal data | low |

### 3.2 Pipeline

```
on transcript or position change:
    for rule in rules: if rule.matches: emit candidate(type, aircraft, feed, transmissions)
candidate:
    dedupe_key = f"{type}:{icao24 or feed_id}:{floor(detected_at / 120s)}"
    upsert event by dedupe_key (status 'candidate')
    llm = classify(transcript window of ±3 minutes, positions summary)
         -> {is_event: bool, type, severity, title (≤ 70 chars), summary (≤ 140 chars), confidence}
    if not llm.is_event or llm.confidence < 0.6: status -> 'rejected'
    elif severity == 'high' or type == 'hijack': enqueue review; reviewer confirms -> 'confirmed'
    else: status -> 'confirmed'
    confirmed -> outbox -> published (published_at set exactly once)
```

Titles are plain and factual ("Bird strike on departure, returning to land on 28L"). No exclamation marks, no speculation about causes or casualties.

### 3.3 Push

- Match `alert_subscription` by airport, feed, aircraft followed, event type, min severity.
- Caps: 1 push per event per user (ledger), 5 per user per day (configurable), quiet hours from device local time.
- Never push `hijack` automatically; never push `banter` unless the user opted into banter.

## 4. Home feed ranking

```
score(card) = recency(card) * (severity_weight + 0.6 * log10(1 + views)) * proximity(card)
recency     = exp(-age_minutes / 90)
severity_weight = {high: 3, medium: 2, low: 1}
proximity   = 1.5 if airport pinned; 1.25 if within 150 km of the user; else 1.0
```

Sections: "Happening now" (events, last 6 h), "Busy now" (airports whose transmissions per 15 min exceed 1.5x that hour's 4-week median), "Banter", "Top replays" (most viewed this week). Pinned airports always render first as cards.

## 5. Tiers, quotas and the free experience

| Capability | Free | Premium (monthly, annual, flight pass, student) |
| --- | --- | --- |
| Live audio | `d60` (60 s delayed) everywhere; `rt` at one home airport | `rt` everywhere |
| Captions / balloons | None live; on home airport, none (audio + map only) | Live word by word |
| Talking-aircraft highlight | On the 60 s delay | Live |
| Map and ADS-B | Yes, positions delayed 60 s when listening delayed | Live |
| Follow + AutoSwitch | Can start, shows paywall after 2 minutes | Yes |
| Replay | 3 per day, last 24 h | Monthly/pass: 24 h; annual: 30 days |
| Downloads, clips | Share links only | Download audio and captioned video |
| Alerts | 1 airport, high severity only | All |
| Learn ATC | First 2 lessons per track | All |
| Logbook | Yes | Yes |

Home airport: chosen in onboarding (nearest covered) and changeable once per 7 days.

## 6. Paywall rules

1. Shown only when a premium feature is tapped, or from Settings. Never on launch, never before onboarding ends.
2. Always has a close button that returns to the previous screen.
3. Prices come from RevenueCat offerings in the store currency. Annual shows the per-month equivalent.
4. Trial (7 days) on monthly and annual; none on the flight pass. Annual is preselected.
5. The trial timeline is always visible for trial plans: Today (everything unlocked), Day 5 (reminder), Day 7 (price billed unless cancelled).
6. Day-5 reminder: local notification scheduled at purchase plus a server push from the entitlement webhook; both cancelled if the user cancels.
7. Cancel flow: link to the store's manage-subscription page; no retention dark patterns. One optional win-back offer may be shown once, after cancellation completes, never before.
8. Copy: outcome first ("Hear it live, not a minute late"), no exclamation marks, no fake urgency or countdowns.
9. Restore purchases always visible.

## 7. Prices (store-configured; reference)

| Plan | USD | CAD | GBP | INR |
| --- | --- | --- | --- | --- |
| Flight pass (24 h, no renewal) | 1.99 | 2.79 | 1.49 | 49 |
| Monthly (7-day trial) | 6.99 | 9.49 | 4.99 | 199 |
| Annual (7-day trial) | 49.99 | 69.99 | 39.99 | 1,499 |
| Student annual | 50% off | 50% off | 50% off | 50% off |

## 8. Logbook (gamification)

- Stats: hours listened (sum of foreground and background playback), current streak (consecutive local days with ≥ 5 minutes listening), airports heard.
- Stamps (server-defined in `content/stamps.yaml`): e.g. First Mayday (heard a published emergency live or within 10 minutes), Go-around x10, Night owl (listened 00:00–04:00 local), Gate to gate (followed one flight from Ground to Ground), Canuck (3 Canadian towers), Heavy spotter (50 heavies heard).
- Awarded server-side from listening sessions reported by the app (`POST /v1/sessions/listening`), idempotent per stamp per user.
- No leaderboard (avoids incentives to farm emergencies).

## 9. Search

Ranking: exact ICAO/IATA match → exact callsign/flight live now → tail number → city/name trigram similarity → ARTCC. Flight numbers map to callsigns via the telephony table (UA 574 → UAL574). Blocked tails never returned.

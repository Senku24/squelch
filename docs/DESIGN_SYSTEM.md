# Design system: comic over a night map

Squelch looks like a comic book laid over a night-time airport. The map stays dark and real; everything we add on top (panels, buttons, speech balloons, stickers) is cream paper with thick ink outlines and a hard offset shadow. Radio transmissions appear as speech balloons from the tower or the aircraft that is talking. This supersedes the "Visual language" section of `docs/PRD.md`.

Reference screens: `design/preview/index.html`. Tokens: `design/tokens.json` (source of truth) and `design/tokens.css`.

## Principles

1. **The map is the stage, balloons are the dialogue.** Never cover the talking aircraft with a balloon; anchor the balloon's tail to it.
2. **One accent per job.** Cyan = listen/primary action. Violet = following. Red = on air and emergencies. Everything else is ink on paper or paper on navy.
3. **No gradients, no glows.** Plain navy page colour. Emphasis comes from ink outlines, a coloured fill on one element, or halo rings (stroke only).
4. **Every control names its action.** "Start listening free", "Follow", "Back to live". No "Learn more", no "Get started".
5. **Show, don't wall.** The free app is useful. The paywall explains with a picture (60 s behind vs live) and an honest trial timeline.
6. **Numbers roll.** Every changing number (speed, altitude, listeners, timers, counts) animates its digits with tabular figures.

## Colour

| Token | Hex | Use |
| --- | --- | --- |
| `color.base` | #1C2440 | Page background (plain, never a gradient) |
| `color.map.water` | #0E1524 | Map background |
| `color.map.land` | #161F31 | Map land |
| `color.map.apron` | #1B2638 | Airport apron |
| `color.map.infield` | #2E5546 | Grass between runways |
| `color.map.runway` | #2A3142 | Runways |
| `color.map.taxiline` | #D9A441 | Taxiway centrelines, hold-short bars, taxiway letters |
| `color.map.label` | #AEB8C8 | Runway numbers |
| `color.paper` | #FBF8F1 | Panels, balloons, sheets, cards |
| `color.ink` | #11131B | Text on paper, outlines |
| `color.ink.shadow` | #070910 | Hard offset shadows |
| `color.muted` | #5D6475 | Secondary text on paper |
| `color.onBase` | #FBF8F1 | Headings on navy |
| `color.onBase.muted` | #AAB2C4 | Secondary text on navy |
| `color.cyan` | #33DCCB | Listen, play, primary CTA, talking-aircraft rings (ATC context) |
| `color.cyan.tint` | #E4FBF7 | Selected plan card fill, pilot reply bubble in lessons |
| `color.violet` | #8E7CFF | Following state, followed aircraft tag, trail |
| `color.violet.tint` | #D9D3FF | Follow action chip |
| `color.red` | #FF4A3D | ON AIR pill, emergency burst, emergency trail |
| `color.red.tint` | #FFB4AC | Stamps |
| `color.gold.tint` | #FFE7A8 | Stamps |
| `color.lock` | #2A3248 | Free-tier preview panel background |

Contrast: ink on paper 17:1; muted on paper 5.9:1; onBase.muted on base 7.4:1. Keep all text ≥ 4.5:1.

## Type

| Token | Font | Size / line | Use |
| --- | --- | --- | --- |
| `type.display` | Bangers | 50–52 / 0.95 | Screen headlines (onboarding, paywall) with 4 px ink text-shadow on navy |
| `type.title` | Bangers | 34 / 1 | Wordmark, screen titles, stat numbers |
| `type.code.lg` | Bangers | 32–34 / 1 | Airport codes on cards |
| `type.code.md` | Bangers | 20–26 / 1 | Codes in lists, channel names, callsign in follow sheet (30) |
| `type.section` | Bangers | 24 / 1.1 | Section headings on navy ("Pinned", "Happening now") |
| `type.balloon` | Inter 700 | 15 / 1.3 | Speech balloon text |
| `type.body` | Inter 600 | 14 / 1.35 | Body on paper |
| `type.label` | Inter 700–800 | 11–13 | Balloon speaker label, metadata, buttons |
| `type.button` | Inter 800 | 13–17 | Buttons |

Bangers (SIL OFL) and Inter (SIL OFL) are bundled. Bangers is display only: never for sentences longer than 8 words, never below 15 px. All numerals use tabular figures.

## Shape and material

| Token | Value |
| --- | --- |
| `stroke.panel` | 2.5 px ink |
| `stroke.small` | 2 px ink (tags, chips, small pills) |
| `radius.panel` | 14 px |
| `radius.balloon` | 18 px |
| `radius.button` | 12 px |
| `radius.sheet` | 22 px top corners |
| `radius.caption` | 4 px (Meanwhile boxes look like comic caption boxes) |
| `shadow.panel` | 4 px 4 px 0 #070910 |
| `shadow.button` | 3 px 3 px 0 #070910 |
| `shadow.pressed` | 1 px 1 px 0 and translate(2 px, 2 px) |
| `space` | 4, 8, 10, 12, 14, 16, 18, 22 px; screen gutter 16 px |
| touch target | ≥ 44 × 44 pt |

## Components

| Component | Spec |
| --- | --- |
| **Panel** | Paper fill, 2.5 px ink stroke, 14 px radius, 4/4/0 shadow |
| **Speech balloon** | Panel with 18 px radius, 10/12 padding, max width 270. Header row: 8 px dot (cyan ATC, violet followed aircraft, red emergency) + speaker label (Inter 800 11, muted). Text: Inter 700 15. Tail: 22×16 triangle with ink stroke on its two slanted edges, overlapping the balloon border so the border is hidden under the tail. Tail points at the anchor (tower icon or aircraft). Positions: tail down-left, down-right, up-left |
| **Caption box** | Panel with 4 px radius. Bangers label "Meanwhile…" / "Heads up…" then Inter 600 13 text. Used for hand-offs and notices |
| **Burst sticker** | 14-point star polygon, red fill, 3 px ink, Bangers white text with thin ink stroke, rotated −12° to +10°. Used for MAYDAY on emergency cards and replays, and small promos. Never more than one per screen |
| **ON AIR pill** | Red fill, 2 px ink, 8 px radius, Bangers 16 white; breathing opacity 2 s loop |
| **Primary button** | Cyan fill, ink text Inter 800, 2.5 px ink, 12 px radius, 3/3/0 shadow; pressed state moves 2 px and shrinks shadow |
| **Secondary button** | White fill, same outline; for "Transcript", "Flight log", "Back to live", ±15 s |
| **Icon button** | 44×44 paper, outline, icon 18–20 px stroke icons that depict the label (search, logbook book, 3D cube, recenter target, back chevron, close X, download, share) |
| **Segmented switch (well)** | Recessed track: #0E1326 fill, 2 px ink, inner shadow; selected option is a raised paper knob with 2 px ink and 2/2/0 shadow. Never flat black tabs. Selection animates with a critically damped spring (no overshoot) |
| **Bottom sheet** | Paper, 2.5 px ink top border, 22 px top radius, padding 14/16/28 |
| **Airport card** | Panel 96 px wide: code (Bangers 34), city (Inter 600 11 muted), live dot + listener count (rolling digits) |
| **Event card** | Panel: map thumbnail (136 px tall, ink bottom border) with a quoted balloon overlay and an optional burst; metadata line; headline Inter 800 17 |
| **Plan card** | Radio-style card: ring + dot, name, sub line, price (Bangers 24) + period; selected = cyan tint fill and 4/4/0 shadow; "Best value" red sticker rotated 3° |
| **Trial timeline** | Three nodes on a dashed ink line: Today (cyan node), Day 5, Day 7 with billed price |
| **Stamp** | 86 px circle, 3 px ink, tinted fill, rotated −6° to +5°, icon + Bangers title; locked stamps at 45% opacity with a lock icon |
| **Aircraft** | White top-down silhouette with 1.6 px ink outline, rotated to track, scaled by category (light 0.85, narrowbody 1.0–1.25, heavy 1.45) |
| **Aircraft tag** | Paper rect 20 px tall, 2 px ink, Inter 800 11 callsign; cyan fill when talking, violet when followed, red in emergencies |
| **Halo rings** | Two 2 px stroke rings expanding from r=18 to 2.1×, fading, 1.4 s loop, second ring delayed 0.7 s; colour by context |
| **Trail** | 2.5–4 px stroke behind followed or emergency aircraft; dashed cyan for the talking aircraft's predicted path |
| **Tower icon** | Small tower glyph with cyan cab, anchor for ATC balloons |
| **Waveform** | 14 bars 3 px wide, ink on paper or cyan on navy, scaleY animation while audio plays |

## Motion

All motion is spring-based and critically damped (no bounce on controls). Reduced motion turns off halos, typing, pop-in and waveform animation, and replaces camera moves with cuts.

| Moment | Motion |
| --- | --- |
| New transmission | Balloon pops in (scale 0.92 → 1, opacity 0 → 1, 320 ms, ease-out), text reveals word by word in sync with audio word timings from the transcript (`words[].t0`) |
| Speaker focus | Camera eases to keep the talking aircraft in the upper-middle third (offset upward by the sheet height), 700 ms critically damped; skipped if the user panned in the last 10 s or turned off auto-camera |
| Previous balloon | Shrinks to 85% and fades to 0 over 400 ms when the next transmission starts on the same feed; ATC and pilot balloons can coexist (one each) |
| Aircraft | Positions interpolated at 60 fps between 1 Hz fixes with heading smoothing; never jump |
| Hand-off | Caption box slides down from the header (spring), stays 4 s, collapses |
| Channel switch | Well knob slides (spring); audio crossfades 150 ms |
| Numbers | Rolling digits per digit column, 300 ms, tabular figures |
| Paywall plan select | Card lifts (shadow 2 → 4 px) and fills cyan tint; CTA label rolls to the new text |
| Stamp earned | Stamp drops in with a 6° rotation settle (critically damped), haptic success |
| Emergency burst | Appears with scale 0.8 → 1 and a single 4° wobble, once; no looping |

## Accessibility

- VoiceOver/TalkBack: balloons are announced as "<speaker>: <text>" live regions (polite) only when the user enables "Read transmissions aloud"; otherwise focusable but not auto-announced (audio is already playing).
- Dynamic Type up to XXL: balloons grow in height, max width stays 270; sheet content scrolls.
- Colour is never the only signal: talking/following/emergency also differ by label text in tags and balloon headers.
- Captions toggle and text size setting in Settings; high-contrast mode thickens strokes to 3 px.
- Haptics: light on channel switch, success on stamp, warning on emergency alert open.

## Map style

See `design/map-style.md` for the MapLibre style layers and colours.

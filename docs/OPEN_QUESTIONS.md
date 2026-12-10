# Open questions

Each has an assumption to build against now. When the product owner answers, update this file and `docs/DECISIONS.md`.

| # | Question | Assumption until answered |
| --- | --- | --- |
| 1 | Final product name and brand | "Squelch" placeholder in one constant `APP_NAME`; bundle ids `com.example.squelch` |
| 2 | Can LL-HLS (400 ms parts) hit p95 < 6 s on cellular? | Yes; WP5 latency harness decides. Fallback: WebRTC for premium on top 20 feeds |
| 3 | Free users: captions and highlights on the 60 s delay? | Highlights delayed, no captions; balloons show "· · ·" with speaker label |
| 4 | Free home airport: real-time with captions? | Real-time audio and map, no captions |
| 5 | Build vs license transcription for launch | Build (faster-whisper + fine-tune). Enhanced Radar's API is a competitor; do not depend on it |
| 6 | AutoSwitch data source | Instruction parsing + airport/TRACON/ARTCC geometry from FAA NASR and Nav Canada data |
| 7 | Which LADD/owner block list, refresh rate | FAA LADD list via the FAA's industry data access (to be licensed); daily refresh; manual owner requests via support |
| 8 | Keep raw audio beyond 30 days for model training | No |
| 9 | Student plan verification | RevenueCat offering with a promo code issued after verification by a third-party student service; out of scope for launch builds, keep the product id |
| 10 | Which receivers and sites first | Top 30 US airports by listener demand plus the 3 Canadian ACCs and top 15 Canadian airports (pending legal) |
| 11 | Android at launch? | Yes, same release as iOS |
| 12 | Which UK partner for Ofcom authorisation; which Indian partner for AAI/DoT | Not a code dependency; editions ship without local audio |
| 13 | Web player | Out of scope; web is share pages only |
| 14 | LLM provider for event confirmation | Any provider behind an interface `EventClassifier`; configurable model id |

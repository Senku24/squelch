# Learn ATC lessons

One YAML file per lesson. `make lessons` validates them, synthesises each line with TTS (voice profile per edition and role) and uploads audio. Phraseology follows ICAO Doc 4444 and each country's AIP; UK lessons use UK CAA CAP 413 phrasing, India lessons use AAI/DGCA phrasing in Indian English, US lessons use FAA JO 7110.65 phrasing.

```yaml
id: in-bom-01-pushback          # unique, used as lesson.id
edition: IN                      # US | CA | UK | IN
track: pushback-to-takeoff
ordinal: 3
title: Pushback to takeoff at Mumbai
free: false
airport: VABB
lines:
  - speaker: Air India 101       # balloon label
    role: pilot                  # pilot | atc
    voice: pilot_in_male_1       # TTS voice profile
    text: Mumbai Ground, Air India 101, stand 42, request pushback.
  - speaker: Mumbai Ground
    role: atc
    voice: atc_in_female_1
    text: Air India 101, pushback approved, face west.
  - quiz:
      prompt: What does the pilot read back?
      choices:
        - Pushback approved, facing west, Air India 101.
        - Cleared for takeoff, Air India 101.
        - Taxi to holding point, Air India 101.
      answer_index: 0
```

## Voices and build

Voice profiles are named `<role>_<edition>_<gender>_<n>` (for example `atc_uk_female_1`); the builder maps
each to a Piper model, macOS `say` voice or espeak-ng voice for that edition's accent.

```sh
make lessons                                   # or:
services/asr/.venv/bin/python services/asr/scripts/build_lessons.py --validate-only
services/asr/.venv/bin/python services/asr/scripts/build_lessons.py --engine auto --out build/lessons [--upload]
```

Output: content-hashed audio (`<ED>/<id>/<NN>-<hash>.m4a`), one JSON per lesson, `manifest.json` and an
idempotent `lessons.sql` upsert. Unchanged lines are reused, so re-runs are cheap and deterministic.

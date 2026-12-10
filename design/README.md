# Design files

- `preview/index.html`: open in a browser to see every approved screen; click through the prototype links. Fonts (Bangers, Inter) load from Google Fonts; offline they fall back to system fonts.
- `screens/*.dc.html`: the source artboards from the Claude Design canvas. They use a small template runtime (`support.js`, `<x-dc>`, `<sc-for>`, `{{holes}}`) that is not included; treat them as reference markup. The previews are the same screens flattened to plain HTML.
- `tokens.json` / `tokens.css`: design tokens. Generate Swift and Kotlin themes from `tokens.json`.
- `map-style.md`: MapLibre night map style.

Live canvas: https://claude.ai/artifact/GaabD77qfgL2qnjQXLyi4T

The previews are static mockups at 390 × 844 pt (paywall 390 × 1160 because it scrolls). Implement the states and motion in `docs/SCREENS.md` and `docs/DESIGN_SYSTEM.md`, which go beyond what a static mockup shows.

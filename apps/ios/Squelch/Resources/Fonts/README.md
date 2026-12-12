# Fonts

The design system uses Bangers (display) and Inter (UI), both SIL Open Font License 1.1.
They are not in `design/`, so none are bundled. Drop the `.ttf`/`.otf` files here and they are
registered at launch by `FontRegistry.registerFonts(in:)`; until then the app falls back to the
system font (heavy condensed for display, SF for UI). Include each font's `OFL.txt` alongside it.

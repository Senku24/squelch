# Squelch handoff for Claude Code

Everything Claude Code needs to build Squelch, a live ATC radio app for the USA, Canada, UK and India.

## Start here

1. Put this folder at the root of an empty git repository.
2. Open it with Claude Code. It reads `CLAUDE.md` automatically.
3. Ask: "Read CLAUDE.md and IMPLEMENTATION.md, then start work package 0." Or run the slash command `/next-task`.

## What is in the folder

| Path | What it is |
| --- | --- |
| `CLAUDE.md` | Standing instructions: non-negotiables, stack, repo layout, how to work, definition of done |
| `IMPLEMENTATION.md` | The build plan: ordered work packages, each with tasks, files and acceptance checks |
| `TASKS.md` | Checklist Claude Code ticks off as it goes |
| `docs/PRD.md` | Research teardown of the reference app, review analysis, legal findings and the full PRD |
| `docs/MARKETS_AND_LEGAL.md` | What each market gets, legal basis, kill switch rules |
| `docs/BACKEND.md` | Backend design: services, data model, interfaces, failures, authz, idempotence, SLOs |
| `docs/BUSINESS_LOGIC.md` | Algorithms with pseudocode: attribution, AutoSwitch, events, ranking, tiers, paywall |
| `docs/DESIGN_SYSTEM.md` | Comic design language: tokens, type, components, motion, accessibility |
| `docs/SCREENS.md` | Every screen: layout, data, interactions, states |
| `docs/ACCEPTANCE.md` | Given/When/Then scenarios that define done |
| `docs/OPEN_QUESTIONS.md` | Unresolved decisions with the assumption to use meanwhile |
| `docs/DECISIONS.md` | Log for decisions made during the build |
| `contracts/openapi.yaml` | REST API contract |
| `contracts/websocket.md` | WebSocket messages with JSON schemas |
| `contracts/edge-protocol.md` | Receiver-to-cloud protocol |
| `contracts/events.md` | Internal Redpanda topics and payloads |
| `db/schema.sql` | Postgres + TimescaleDB starting schema with constraints |
| `design/tokens.json`, `design/tokens.css` | Design tokens |
| `design/screens/*.dc.html` | Source of the approved screens (Claude Design canvas format) |
| `design/preview/` | Standalone HTML previews of every screen; open `index.html` |
| `data/README.md` | Data sources for airports, frequencies, maps, block lists |
| `content/lessons/` | Learn ATC lesson format and two sample lessons |
| `.claude/commands/` | Slash commands: `/next-task`, `/verify`, `/screen` |

## Live sources

- PRD doc: https://claude.ai/artifact/A5Hmg6aWjK1os2DsboMY9D
- Screen designs canvas: https://claude.ai/artifact/GaabD77qfgL2qnjQXLyi4T

This folder is a snapshot. If the live doc or canvas changes, re-export.

## Not legal advice

The market rules here come from research, not counsel. Each market needs telecom-law review before live audio launches there.

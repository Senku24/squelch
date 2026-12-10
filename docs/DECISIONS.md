# Decisions log

Append one row per decision made during the build. Never edit past rows; add a new row that supersedes.

| Date | Decision | Reason | Supersedes |
| --- | --- | --- | --- |
| 2026-12-10 | Markets limited to USA, Canada, UK, India; live local audio only in USA and Canada (Canada pending legal) | Legal research in docs/MARKETS_AND_LEGAL.md | — |
| 2026-12-10 | RevenueCat for billing; LL-HLS for live audio; Redpanda; Postgres + TimescaleDB; single region + CDN | docs/BACKEND.md §1 | — |
| 2026-12-10 | Comic design system over a night map; speech balloons for transmissions | Product owner request; docs/DESIGN_SYSTEM.md | PRD "Visual language" section |
| 2026-12-10 | Freemium with 60 s delay, no weekly plan, honest trial timeline | Review analysis in docs/PRD.md | — |
| 2026-12-10 | Entitlements webhook + reconcile cron live inside `services/api`; `services/entitlements` holds package/docs pointer | Permitted by `CLAUDE.md` layout and `docs/BACKEND.md` ("one API service, not microservices") | — |
| 2026-12-10 | Local Docker Compose uses `cgr.dev/chainguard/minio:latest` and host ports 55432 (Postgres) / 56379 (Redis) by default | Avoids Docker Hub pull restrictions on `minio/minio` and local port collisions; internal container ports remain 5432/6379 | — |

# web-share

Small Next.js (App Router) app for:

- **Share pages:** `/c/{slug}` (clip: audio player, transcript balloons, airport/feed, time) and `/e/{id}` (published event: headline, severity, summary, transcript excerpt). It also handles not-found, expired and API-down states, and serves OpenGraph/Twitter cards from `/og/c/{slug}` and `/og/e/{id}`.
- **Universal / app links:** `/.well-known/apple-app-site-association` and `/.well-known/assetlinks.json` (JSON, no redirect). `/a/{icao|feedId}` is a landing page for airport and feed links.
- **Admin** (`/admin`, SSO): review queue (approve/reject with note), feeds (Canada legal flip, kill switch), flags editor.

Deep links: `/c/{slug}` → `squelch://clip/{slug}`, `/e/{id}` → `squelch://event/{id}`, `/a/{uuid}` → `squelch://feed/{id}`, `/a/{ICAO}` → `squelch://airport/{ICAO}`.

## Data

Everything comes from the API (`API_BASE_URL`), per `contracts/openapi.yaml`:

| Page | Endpoint |
| --- | --- |
| Clip | `GET /share/clips/{slug}` (public; 404, 410 when expired) |
| Event | `GET /share/events/{id}` (public; published only) |
| Review | `GET /admin/review`, `POST /admin/review/{id}` |
| Feeds | `GET /admin/feeds`, `PUT /admin/feeds/{id}/legal-status` |
| Flags | `GET /admin/flags`, `PUT /admin/flags/{key}` |

Share data is cached for 30 s. `src/lib/share.ts` copies only whitelisted fields, so a share page can never render icao24, registration, owner or position data, even if the API sends them.

## Admin auth

The admin area uses OIDC authorization code + PKCE against `ADMIN_OIDC_ISSUER`. The ID token's role claim (`ADMIN_OIDC_ROLE_CLAIM`, default `roles`) must contain `admin` (everything) or `reviewer` (review queue only). The session lives in an encrypted (JWE, A256GCM), httpOnly cookie that never outlives the SSO access token, and that token is forwarded to the API as the bearer. Mutations are server actions: they re-check the role and a session-bound CSRF token, and Next adds its own Origin check. Feed transitions are re-derived from fresh API data on the server.

Dev bypass: when `NODE_ENV` is not `production` and `ADMIN_DEV_TOKEN` is set, `/admin/signin` offers a token form. In production the endpoint returns 404 and dev sessions are refused. The Docker image always runs in production mode.

## Commands

```
pnpm --filter web-share dev        # http://localhost:3100
pnpm --filter web-share test       # vitest
pnpm --filter web-share typecheck  # tsc
pnpm --filter web-share lint       # eslint + tsc
pnpm --filter web-share build      # standalone output
docker build -f apps/web-share/Dockerfile .
```

## Environment

See `.env.example`. All values are read at request time.

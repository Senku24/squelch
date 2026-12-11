# Data inventory

Derived from `contracts/openapi.yaml`, `db/schema.sql`, `docs/BACKEND.md` and `docs/PRD.md` (analytics events). **Assumptions are marked.** If the build differs (a crash SDK, ad SDK or new permission), update this file first and then both forms.

Principles: no advertising, no tracking across apps, no data sale, no personal data in URLs, analytics opt-in where the law requires it (PRD), deletion under PIPEDA, UK GDPR and DPDP (see `docs/runbooks/data-deletion-request.md`).

| Data | Source | Purpose | Linked to user? | Retention | Optional? |
| --- | --- | --- | --- | --- | --- |
| Device ID (random app-install UUID, `device_id`) | app | Anonymous session, free-tier quotas (home feed, 3 replays/day) | Yes (device-first account) | Until account deletion | Required |
| Account ID (Sign in with Apple / Google subject) | Apple / Google identity token | Optional sign-in to sync premium and progress across devices | Yes | Until deletion | Optional |
| Email address | Only if the user signs in with Apple/Google and the provider shares it (Apple may relay) | Account recovery, support replies | Yes | Until deletion | Optional |
| Purchase history (product, status, expiry, trial end) | RevenueCat webhooks, store receipts | Entitlements, trial reminders | Yes | Account life; tax records as legally required, then unlinked | Required for purchases |
| Approximate / precise location | iOS/Android location permission, only when granted | Show nearby covered airports (onboarding coverage panel, "Near me") | **Not stored.** Sent once as `near=lat,lon` to list feeds, not logged with an identifier. The client rounds to 2 decimal places (~1 km) — *assumption, implement in clients* | Not retained | Optional |
| Storefront / edition country | store API, IP tiebreak | Edition (US, CA, UK, IN), prices, legal rules | Yes | Account life | Required |
| Push token | APNs / FCM | Incident alerts, day-5 trial reminder | Yes | Until token rotates or deletion | Optional (permission) |
| Alert preferences (airports, types, quiet hours, cap) | app | Alerts | Yes | Until deletion | Optional |
| Home feed, pinned airports, followed flights | app | Core features | Yes | Until deletion | Optional |
| Listening sessions (feed, start, duration) | app (`POST /v1/sessions/listening`) | Logbook streaks and stamps, free-tier limits | Yes | Until deletion | Required for logbook |
| Lesson progress | app | Learn ATC | Yes | Until deletion | Optional |
| Clips the user creates (metadata: feed, time window, share slug) | app | Sharing | Yes | Until deletion (max clip length 5 min) | Optional |
| Airport requests / votes | app | Coverage requests | Yes | Until deletion | Optional |
| Product interaction events (install, first_audio, follow_start, paywall_view, trial_start, purchase, cancel, ...) | app | Product analytics: funnel, paywall fairness | Yes (`user_hash`, pseudonymous) | 13 months (*assumption*) | **Opt-in in UK/CA/IN** (PRD); US default on with opt-out in Settings → Privacy (*assumption*) |
| Air-to-ear latency reports (`player_report`) | app | Audio SLO | No (aggregated into a histogram; not stored per user) | Metrics retention | Required |
| Crash and performance diagnostics | Apple MetricKit / App Store Connect, Google Play Vitals only (*assumption: no third-party crash SDK*) | Stability | No | Platform-managed | Platform setting |
| Support messages | email | Support | Yes | 2 years (*assumption*) | Optional |

**Not collected:** contacts, photos, microphone (the app never records the user), health, financial details (the stores handle payment), browsing history, advertising ID (no ad SDK; ATT prompt not shown), precise location history, sensitive data.

**Not user data, but disclosed in the privacy policy:** aircraft positions (public ADS-B, with FAA LADD and owner-blocked aircraft removed before storage) and air traffic control radio recorded by our own receivers (30-day retention). Private aircraft owners are never identified.

**Third parties that process user data:** Apple and Google (store, sign-in, push); RevenueCat (purchase processor: app user id and receipts); our cloud provider (hosting); the LLM provider (event classification sees **ATC transcripts only**, never user data). No data broker, ad network or analytics SDK that tracks across apps.

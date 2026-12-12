# notifier

Push notifier (WP10). Fans confirmed events out to subscribed users, delivers them through APNs and FCM ledger-first, and sends the day-5 trial reminder ([contracts/events.md](../../contracts/events.md), [BUSINESS_LOGIC §3.3, §5, §6](../../docs/BUSINESS_LOGIC.md)).

```
events.confirmed ─▶ fanout (group notifier-fanout)
   published + fresh + feed live + aircraft not blocked + not hijack
   ─▶ match alert_subscription (airport | feed | aircraft | event_type, min_severity, banter, tier)
   ─▶ quiet hours? no tokens? ─▶ push_fanout decision + push_daily_count (once per event×user)
   ─▶ push.requests {kind: event}
entitlement.changes ─▶ trial (group notifier-trial) ─▶ scheduled_push (due = trial_ends_at − 2 days)
   leader (advisory lock), every minute ─▶ push.requests {kind: trial_reminder}
push.requests ─▶ sender (group notifier-sender)
   ledger first (push_ledger | scheduled_push.sent_at) ─▶ APNs / FCM per device outside quiet hours
```

| Concern | How |
| --- | --- |
| Matching | Subscriptions by airport, feed, aircraft (followed) or event type, at or above `min_severity`. `hijack` is never pushed automatically; `banter` only with `include_banter`. Free users (no trial/active/grace entitlement): airport scope and high severity only. Deleted users are skipped. |
| Markets | Every market (US, CA, UK, IN) may receive alerts about US and live Canadian feeds (MARKETS_AND_LEGAL rule 5). Events on a feed that is not `legal_status='live'` (Canada `pending_legal`, killed feeds) are never pushed. |
| Privacy | Events about a blocked aircraft (`blocked_aircraft` by icao24, or by registration through `aircraft`) are never pushed. Payloads carry only id, kind, title, summary line and deep link: never icao24, registration or owner. Logs use `user_hash` (first 8 bytes of SHA-256 of the user id, same as the API), never raw ids, tokens or emails. |
| Daily cap | `notification_pref.daily_cap` (PUT /v1/alerts), else flag `daily_push_cap` (re-read every minute), else `NOTIFIER_DEFAULT_DAILY_CAP` (5). Counted per user's **local day**: zone = `notification_pref.tz`, else the first device `push_token.tz`, else the market default (US America/New_York, CA America/Toronto, UK Europe/London, IN Asia/Kolkata). Atomic `INSERT … ON CONFLICT DO UPDATE … WHERE sent < cap`. Trial reminders bypass it. |
| Quiet hours | Per device: `push_token.quiet_start/quiet_end` in `push_token.tz` (else the user's zone), falling back to `notification_pref`. Event pushes go only to devices outside quiet hours; when every device is quiet the event push is **suppressed** (an alert hours late is noise; the event stays on Home). Trial reminders are **deferred** to the earliest quiet-hours end. |
| Dedupe | Fan-out: one `push_fanout` row per (event, user) — a replay never re-counts the cap or re-queues; a `pending` row (produced but not confirmed) is re-produced. Sender: `INSERT push_ledger … ON CONFLICT DO NOTHING` (or `UPDATE scheduled_push SET sent_at … WHERE sent_at IS NULL AND cancelled_at IS NULL`) **before** sending; no row inserted means no send. A crash between ledger and send loses a push, never duplicates one (BACKEND §6). |
| Freshness | Events published more than `NOTIFIER_MAX_EVENT_AGE` (30 m) ago and event requests older than `NOTIFIER_MAX_PUSH_AGE` (1 h) are dropped, so a new group can safely start from the earliest record. |
| APNs | HTTP/2, token auth: ES256 JWT (`kid`=`APNS_KEY_ID`, `iss`=`APNS_TEAM_ID`) from the `.p8`, cached 50 min, refreshed on `ExpiredProviderToken`. `apns-topic`=`APNS_TOPIC`, sandbox/production by `APNS_ENV`. High severity is `time-sensitive`. 410 / `BadDeviceToken` / `DeviceTokenNotForTopic` delete the token. |
| FCM | HTTP v1 with an OAuth2 access token from a service-account RS256 JWT (scope `firebase.messaging`), cached until 5 min before expiry. `UNREGISTERED` / 404 delete the token. High severity is `HIGH` priority. |
| Retries | 429, 5xx and transport errors: 4 attempts, exponential backoff from 250 ms, `Retry-After` honoured (≤ 30 s). A process-wide token bucket (`NOTIFIER_SEND_RATE`) guards against push storms. |
| Dry run | Without APNs or FCM credentials (or with `PUSH_DRY_RUN=true`) that platform's sends are logged, so `make dev` works with no secrets. |
| Trial reminder | Each `entitlement.changes` record re-reads the user's latest `entitlement` (the database is the truth; replays and reordering are harmless). Trial + `will_renew` + trial ending > 1 h from now ⇒ `scheduled_push` due at `trial_ends_at − 48 h`; anything else (cancelled auto-renew, converted, expired, refunded) cancels it (§6.6). The drain re-checks the entitlement before producing. |
| Failures | Consumers commit only after a whole batch is handled. Database or broker errors retry in place with backoff (the partition waits). Bad JSON and constraint violations go to `<topic>.dlq.<group>`. |

Roles (`NOTIFIER_ROLES`) let one image run as fanout, sender or trial separately in production; compose runs all three in one process.

## Database

Migration `0007_notifier`: `notification_pref`, `push_fanout`, `push_daily_count`, `scheduled_push`, index `alert_subscription_scope`. `alert_subscription` has row-level security: run the notifier as the table owner or a role with `BYPASSRLS`. Bookkeeping is trimmed hourly by the leader (fan-out rows after 8 days, daily counts after 3, finished scheduled pushes after 90).

## Metrics (`NOTIFIER_METRICS_ADDR`, default 127.0.0.1:9117)

`push_sent_total{result}` (sent, dry_run, invalid_token, retry_exhausted, error, duplicate, stale, cancelled), `push_fanout_total{result}` (matched, requeued, no_match, not_published, unknown_event, stale, blocked, feed_not_live, invalid), `push_suppressed_total{reason}` (cap, quiet_hours, no_token, dedupe, tier, hijack, banter, severity, no_match), `push_trial_reminders_total{result}`, `push_tokens_deleted_total{platform}`, `push_send_seconds{platform}`, `notifier_dlq_total{topic}`, `push_scheduler_leader`, `consumer_lag_messages{group,topic}`. `/healthz` liveness, `/readyz` checks Postgres and Kafka.

## Run

```sh
make dev                                       # compose runs the notifier (dry run without credentials)
cd services/notifier && go test -race ./...    # unit tests (fan-out, sender, trial, APNs/FCM against httptest)
```

Every variable is listed in [.env.example](.env.example).

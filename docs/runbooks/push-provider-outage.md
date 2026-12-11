# Push provider outage (APNs / FCM)

**Alerts:** `PushFailureRateHigh` (page: more than 5% failing for 10 min), `NotifierDown`.

**User impact:** incident alerts arrive late or not at all. The **day-5 trial reminder** is also a push, and the paywall promises it, so reminders must be caught up (CLAUDE.md paywall ethics).

## Steps

1. Push dashboard: failures by `result`. Check the provider status pages (Apple Developer system status, Firebase status).
2. Credentials: `APNS_KEY_ID`/`APNS_TEAM_ID`/`APNS_KEY` expiry or revocation, or a `FCM_SERVICE_ACCOUNT` key that was rotated. 403 responses or `InvalidProviderToken` mean credentials. Rotate them in the secret store and restart the notifier.
3. One provider down: the other keeps sending. Nothing to fail over.
4. Event pushes: the ledger is written *before* the send, so a failed send is not retried automatically. We accept a missed push over a duplicate (BACKEND §6). Users still see the event at the top of Home. For a high-severity event, consider an in-app banner via a flag.
5. **Trial reminders:** after recovery, re-run the reminder job for every trial whose day-5 reminder window passed during the outage (`entitlement.trial_ends_at` within the next 48 h and no reminder ledger row). If a reminder cannot be delivered before billing, support must refund on request, no questions asked. Log it in the incident.
6. Push storms: per-event and per-user daily caps apply. Never raise them during an incident.

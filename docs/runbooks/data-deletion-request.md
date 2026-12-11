# Data deletion, export and block requests (PIPEDA, UK GDPR, DPDP)

**Who:** support, with an engineer on call for anything manual. **Deadline:** acknowledge within 7 days. Complete deletion within **30 days** (ACCEPTANCE A9). This meets the PIPEDA "reasonable time" standard, the UK GDPR one-month limit (Art. 12(3)) and the DPDP Act duties. Record every request in the privacy log: date received, market, channel, identity check, date completed.

## 1. In-app deletion (preferred)

Settings → Privacy → Delete account calls `DELETE /v1/me`. It removes or anonymises:

| Data | Action |
| --- | --- |
| Account, device ids, push tokens | deleted |
| Clips, alerts, lesson progress, logbook, home feed, pinned airports, listening sessions | deleted |
| Usage counters, idempotency keys | deleted (or expire) |
| Entitlement / store transaction records | kept only as tax law requires, unlinked from the device and account (`user_id` nulled), kept for the statutory period then deleted |
| Logs | `user_hash` only, no direct identifiers; logs rotate within 30 days |

Subscriptions are billed by Apple and Google. Deleting the account does **not** cancel the store subscription. The app says so and links to the store's manage-subscriptions page (Guideline 5.1.1(v)).

## 2. Request by email or form (no app access)

1. Verify identity without collecting more data than needed: ask for the RevenueCat app user id shown in Settings → About, or a store receipt order id. Never ask for ID documents.
2. Run the same deletion with the admin tool or `DELETE /v1/me` as that user. Confirm in writing.

## 3. Export (access / portability)

`POST /v1/me/export` (202) produces a JSON archive of the user's account, clips metadata, alerts, progress, logbook and entitlement status, delivered in-app. For emailed requests, send it within 30 days.

## 4. Aircraft owner block request

Anyone may ask us to hide an aircraft (owner privacy; FAA LADD covers most US cases):

1. Verify ownership reasonably (a registration document image, or an email from the address on the registry). Delete the proof after the decision.
2. `INSERT INTO blocked_aircraft (icao24, registration, source, reason) VALUES (..., 'owner', '<ticket>')`. Fusion and the API reload within 60 s. Stored positions are purged, and search, highlights and replays stop showing it (L5).
3. Never reveal a private owner's identity, including in the ticket reply.

## 5. Audio (legal requests)

Raw audio is kept 30 days and then deleted by the retention cron. A legal request to delete specific audio sooner: delete the S3 objects for the transmission ids and set `audio_uri` to null. Record the request in the ticket. If the feed itself must stop, use [kill-switch.md](kill-switch.md).

## Market notes

- **Canada (PIPEDA):** the user may challenge accuracy, and we must respond within 30 days. The privacy officer contact is on the privacy policy.
- **UK (UK GDPR):** one month, extendable by two months for complex requests if we tell the user. The user may complain to the ICO.
- **India (DPDP Act 2023):** honour erasure and grievance requests. The grievance contact is listed in the app and policy. Respond within the period the DPDP Rules set.
- **USA:** honour the same process for every user (state privacy laws vary; one process for all).

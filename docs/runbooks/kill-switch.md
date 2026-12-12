# Kill switch: disable a feed, facility or market

**When:** legal takedown or counsel instruction, a receiver host withdrawing consent, audio that must not be broadcast (e.g. a non-aviation transmission picked up by mistake), or a regulator request. No approval needed to *disable*; re-enabling needs the approver below.

**Effect (MARKETS_AND_LEGAL rule 3, ACCEPTANCE L3):** the API stops issuing stream and history URLs at once. The relay re-reads `legal_status` every 10 s and refuses every playlist, part and segment request, so playback ends within 60 s. Signed URLs expire within 5 minutes anyway. The change is written to `audit_log`.

## Disable

1. Find the feed id: admin console, or `SELECT id, label, market, legal_status FROM feed WHERE label ILIKE '%<name>%';`
2. Disable it with a reason (the reason is required; the schema rejects `disabled` without `kill_reason`):
   ```sh
   curl -fsS -X PUT "$API/v1/admin/feeds/$FEED/legal-status" \
     -H "Authorization: Bearer $ADMIN_TOKEN" -H 'Content-Type: application/json' \
     -d '{"legal_status":"disabled","reason":"<ticket id>: <why>"}'
   ```
   For a whole facility or market, run this for each feed id from `SELECT id FROM feed WHERE facility_id = ...` or `... WHERE market = 'CA'`.
3. Purge the CDN cache for the feed's path prefix `/v1/live/<feed_id>/`. Use the CDN console or Terraform output `cdn_purge_hint`. Cached 2 s segments would otherwise stay servable for up to `max-age=120`.
4. Verify:
   - `GET /v1/feeds/$FEED/stream` returns 404 `feed_disabled` (or 403);
   - the Audio path dashboard shows `relay_requests_total{code="404"}` rising for the feed;
   - `SELECT * FROM audit_log WHERE target LIKE '%'||'$FEED'||'%' ORDER BY id DESC LIMIT 1;` shows the action.
5. Archive: history and replay URLs are refused too. If counsel requires deletion of stored audio, follow [data-deletion-request.md](data-deletion-request.md) §Audio.

## Re-enable

Only with written approval from counsel or the product owner, recorded in the ticket. Never re-enable a Canadian feed unless [canada-legal-flip.md](canada-legal-flip.md) has been done.

```sh
curl -fsS -X PUT "$API/v1/admin/feeds/$FEED/legal-status" -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H 'Content-Type: application/json' -d '{"legal_status":"live","reason":"<ticket>: approved by <name>"}'
```

Playback works again within about 10 s (relay refresh).

## Drill

Run quarterly and before launch, against staging, on a US feed:

```sh
cd tools/drills && SQUELCH_API_URL=https://api.staging... SQUELCH_ADMIN_TOKEN=... DATABASE_URL=... go run ./cmd/drill killswitch --feed <id>
```

It fails if URLs are still issued 2 s after the disable, or if a playing client is not cut off within 60 s, and it always restores the feed. Keep `.drills/killswitch.json` with the release evidence.

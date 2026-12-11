# Canada legal flip: pending_legal → live

Canadian feeds ship as `legal_status = 'pending_legal'` and are invisible (`/v1/feeds` omits them, `/stream` returns 404). They may go live only after **both**:

1. A written counsel opinion on Radiocommunication Act s.9(2) for our model, and
2. NAV CANADA's response to our consent request (MARKETS_AND_LEGAL "Licence applications").

## Steps

1. Put both documents in the legal folder and link them in a ticket titled "Canada audio go-live". The product owner approves in the ticket.
2. Choose the scope: list the feed ids, e.g. `SELECT id, label FROM feed WHERE market = 'CA' AND legal_status = 'pending_legal';`. Start with one feed.
3. Dry run on staging: flip the feed there, then run `go run ./cmd/drill legal --allow-ca-live` and `go run ./cmd/drill killswitch --feed <ca feed>`. Both must pass.
4. Production, one feed:
   ```sh
   curl -fsS -X PUT "$API/v1/admin/feeds/$FEED/legal-status" -H "Authorization: Bearer $ADMIN_TOKEN" \
     -H 'Content-Type: application/json' -d '{"legal_status":"live","reason":"<ticket>: counsel opinion <ref>, NAV CANADA <ref>"}'
   ```
5. Verify with a CA-storefront session: the feed appears in `/v1/feeds?airport=CYYZ`, `/stream` returns a grant, audio plays, and the `audit_log` row exists.
6. Watch the Audio dashboard for 24 h, then flip the remaining approved feeds.
7. Update `docs/OPEN_QUESTIONS.md` and `docs/DECISIONS.md` (date, scope, references). From now on, run the legal drill with `--allow-ca-live`.

## Roll back

Use the kill switch ([kill-switch.md](kill-switch.md)) with reason "Canada roll-back". Setting the feed back to `pending_legal` also hides it.

Never flip a feed whose `market` is not `CA` or `US`. UK and IN feeds cannot exist (database CHECK `feed_market_audio_allowed`).

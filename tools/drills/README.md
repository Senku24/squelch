# Launch drills (WP15)

Go CLI that proves the legal controls work on a running stack. It never touches LiveATC, Broadcastify or any third-party stream: it only talks to our API and our relay.

```sh
cd tools/drills
SQUELCH_ADMIN_TOKEN=... go run ./cmd/drill killswitch            # ACCEPTANCE L3
DATABASE_URL=postgres://... go run ./cmd/drill legal              # ACCEPTANCE L1, L2, L4
```

Exit status: `0` pass, `1` drill failed, `2` usage or setup error. Each run prints its steps and writes `.drills/<drill>.json`.

## killswitch

1. Mints an anonymous session and gets a stream grant for `--feed` (must be live).
2. Starts a player that keeps the session alive the way a client does: playlist reloads with `_HLS_msn` and the newest segment. The origin allows these until `exp + 3600 s`, so only the kill switch can stop them.
3. `PUT /v1/admin/feeds/{id}/legal-status {"legal_status":"disabled","reason":...}`.
4. **New URLs refused:** `GET /v1/feeds/{id}/stream` must stop returning 200 within `--grace` (2 s), and `GET /v1/feeds/{id}` must return 404.
5. **Playback stops:** the player must get a 403/404/410 from the origin within `--stop-deadline` (60 s).
6. With `DATABASE_URL`, an `audit_log` row naming the feed must exist.
7. **Re-enable:** sets the feed back to `live` (always, even after a failed step, unless `--no-restore`) and checks that a new grant plays within `--restore-within` (45 s).

The feed is restored to `live` only because the drill refuses to start unless the feed was live, so a pending Canadian feed is never made live by this drill.

## legal

- With `DATABASE_URL`, inside a transaction that is always rolled back: inserting a `UK` and an `IN` feed, and moving an existing feed to `UK`, must each fail with `check_violation` on `feed_market_audio_allowed`. It also counts feeds attached to UK/IN facilities (must be 0) and live Canadian feeds (must be 0 until `--allow-ca-live`).
- With `SQUELCH_ADMIN_TOKEN`: making an unknown feed id live returns 404.
- UK and IN sessions: `/v1/config` has `local_audio_available=false`, and `/v1/feeds?near=` around Heathrow and Delhi lists no UK/IN feed.
- A pending Canadian feed (`--ca-feed`, or the first one found in the database) returns 404 from `/v1/feeds/{id}` and `/stream`.

## Environment

| Variable | Default | Meaning |
| --- | --- | --- |
| `SQUELCH_API_URL` | `http://localhost:8080` | API base URL |
| `SQUELCH_ADMIN_TOKEN` | — | Admin credential (role `admin`) for `/v1/admin/*`. Never commit it |
| `SQUELCH_ADMIN_HEADER` | `Authorization` (Bearer) | Header name if the admin gateway expects another one |
| `DATABASE_URL` | — | Enables database checks (legal) and the audit check (killswitch) |
| `DRILL_FEED` | dev seed SFO Tower | Live feed for the kill-switch drill |
| `DRILL_CA_FEED` | — | Pending Canadian feed to probe |

Tests: `go test ./...` runs both drills against an in-process fake API and relay.

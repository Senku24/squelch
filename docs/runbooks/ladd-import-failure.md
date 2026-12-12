# LADD import failure or stale block list (privacy)

**Alerts:** `LADDImportFailed` (ticket), `LADDImportMissing` (ticket), `BlocklistRefreshFailing` (page), `BlocklistStale` (page: the API's block list is more than 10 min old).

**Why it matters:** FAA LADD and owner-blocked aircraft must be dropped **before storage** and never shown (CLAUDE.md privacy rule, ACCEPTANCE L5). A stale list can leak a newly blocked aircraft. A truncated list must never *unblock* aircraft.

## Nightly LADD import failed

1. Find the result label: `error` (download or parse) or `refused_shrink`. The import refuses to drop more than 10% of the `source='ladd'` rows (DECISIONS 2026-12-11).
2. `error`: check that `LADD_SOURCE` is reachable and the FAA data access credentials are still valid. Download the file by hand and compare row counts with yesterday's. Re-run by restarting fusion during the import window, or wait for the next night. **The previous list stays in force**, so nothing is unblocked.
3. `refused_shrink`: never override it blindly. Diff the new file against the stored rows (`SELECT count(*) FROM blocked_aircraft WHERE source='ladd'`). If the FAA really removed many entries (confirmed in their release notes), apply it with a reviewed one-off import and record that in the ticket.

## Block list stale or refresh failing (page)

1. Fusion and API both reload `blocked_aircraft` every 60 s. Check Postgres connectivity from both (see [api-errors.md](api-errors.md)).
2. If the API cannot refresh for more than 10 min, **stop serving positions**: set flag `positions_enabled=false`. The map goes blank, which is better than leaking a blocked aircraft.
3. After recovery, fusion purges stored positions of newly blocked aircraft (`blocked_positions_purged_total`).

## Owner block request (support)

See [data-deletion-request.md](data-deletion-request.md) §Aircraft owner. Insert `blocked_aircraft` with `source='owner'`. It takes effect within 60 s, and past positions are purged.

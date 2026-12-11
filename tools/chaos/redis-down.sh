#!/usr/bin/env bash
# Redis down: leases, rate limits and idempotency keys are affected. Ingest leases expire in
# 10 s, so audio may blip; it must come back by itself within 60 s of Redis returning.
source "$(dirname "$0")/lib.sh"
OUTAGE="${OUTAGE_SECONDS:-60}"
preflight

log "fault: stopping redis for ${OUTAGE} s"
"${COMPOSE[@]}" stop redis >>"$REPORT" 2>&1
on_restore "${COMPOSE[@]}" start redis

prev=$(latest_msn || true); sleep "$OUTAGE"; cur=$(latest_msn || true)
if [ -n "$cur" ] && [ -n "$prev" ] && (( cur > prev )); then
  pass "audio continued during a ${OUTAGE} s Redis outage (msn $prev -> $cur)"
else
  log "info: audio paused during the Redis outage (msn ${prev:-?} -> ${cur:-?}); lease renewal needs Redis"
fi
log "info: api /readyz = $(http_code "$API_OPS/readyz"), ingest /readyz = $(http_code "$INGEST_OPS/readyz")"

log "recover: starting redis"
run_restores
STREAM_URL=""
flows() { [ -n "$STREAM_URL" ] || get_stream_url; a=$(latest_msn); sleep 4; b=$(latest_msn); [ -n "$a" ] && [ -n "$b" ] && (( b > a )); }
wait_until 60 "audio flowing again after Redis returns" flows || true
finish

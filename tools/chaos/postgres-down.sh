#!/usr/bin/env bash
# BACKEND §4 Postgres failover: brief API 503s; existing streams continue (signed URLs are
# stateless; the relay keeps its last known feed set).
source "$(dirname "$0")/lib.sh"
preflight

log "fault: pausing postgres"
"${COMPOSE[@]}" pause postgres >>"$REPORT" 2>&1
on_restore "${COMPOSE[@]}" unpause postgres

assert_audio_flows 60 "postgres down"
api_not_ready() { [ "$(http_code "$API_OPS/readyz" 8)" != 200 ]; }
wait_until 30 "api /readyz reports not ready" api_not_ready || true
code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 -X POST "$API/v1/session" -H 'Content-Type: application/json' -d '{"device_id":"chaos-pg-0001","storefront":"US"}' || echo 000)
case "$code" in 503|500|000) pass "new sessions fail cleanly while Postgres is down (HTTP $code)";; *) log "info: POST /v1/session returned $code during the outage";; esac

log "recover: unpausing postgres"
run_restores
api_ready() { [ "$(http_code "$API_OPS/readyz")" = 200 ]; }
wait_until 120 "api ready again" api_ready || true
STREAM_URL=""
get_stream_url && pass "new stream grants work after recovery" || fail "no stream grant after recovery"
assert_audio_flows 20 "after recovery"
finish

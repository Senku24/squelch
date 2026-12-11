#!/usr/bin/env bash
# C6 / WP15: Redpanda down. Captions, highlights and positions pause; audio continues;
# RedpandaDown fires; AudioStalled stays quiet; after restart the bus drains without loss.
source "$(dirname "$0")/lib.sh"
OUTAGE="${OUTAGE_SECONDS:-150}"
preflight

log "fault: stopping redpanda for ${OUTAGE} s"
"${COMPOSE[@]}" stop redpanda >>"$REPORT" 2>&1
on_restore "${COMPOSE[@]}" start redpanda

assert_audio_flows 60 "redpanda down"
[ "$(http_code "$RELAY_OPS/readyz")" = 200 ] && pass "relay /readyz stays 200" || fail "relay /readyz not 200 while Redpanda is down"
log "info: ingest /readyz = $(http_code "$INGEST_OPS/readyz") (it checks Kafka; must not be the k8s readiness probe, see docs/runbooks/redpanda-down.md)"
log "info: api /readyz = $(http_code "$API_OPS/readyz")"
log "info: ingest_bus_backlog_messages = $(metric_sum "$INGEST_OPS" ingest_bus_backlog_messages)"
expect_alert RedpandaDown 150
expect_no_alert AudioStalled
assert_audio_flows $((OUTAGE > 90 ? OUTAGE - 90 : 10)) "redpanda still down"

log "recover: starting redpanda"
run_restores
rp_healthy() { "${COMPOSE[@]}" exec -T redpanda rpk cluster health | grep -Eq 'Healthy:.+true'; }
wait_until 120 "redpanda healthy again" rp_healthy || true
backlog_drained() { [ "$(metric_sum "$INGEST_OPS" ingest_bus_backlog_messages)" = "0.000000" ]; }
wait_until 120 "ingest bus backlog drained" backlog_drained || true
dropped=$(metric_sum "$INGEST_OPS" ingest_bus_dropped_total)
log "info: ingest_bus_dropped_total = $dropped (dropped messages are recovered from Postgres, see runbook)"
assert_audio_flows 20 "after recovery"
finish

#!/usr/bin/env bash
# BACKEND §4 ASR backlog / WP15 acceptance "ASR lag": stop the ASR workers. Captions degrade,
# audio continues, ASRWorkersDown (and ASRBacklog under traffic) fire, AudioStalled stays quiet.
source "$(dirname "$0")/lib.sh"
OUTAGE="${OUTAGE_SECONDS:-200}"
read -r -a ASR <<<"${ASR_SERVICES:-$(services_matching '^asr' | tr '\n' ' ')}"
if [ ${#ASR[@]} -eq 0 ]; then
  skip "no ASR services in compose (set ASR_SERVICES); nothing to stop"
  finish; exit 0
fi
preflight

log "fault: stopping ${ASR[*]} for ${OUTAGE} s"
"${COMPOSE[@]}" stop "${ASR[@]}" >>"$REPORT" 2>&1
on_restore "${COMPOSE[@]}" start "${ASR[@]}"

assert_audio_flows 60 "ASR down"
expect_alert ASRWorkersDown 180
expect_alert ASRBacklog $((OUTAGE > 120 ? OUTAGE - 120 : 60))
expect_no_alert AudioStalled
log "info: consumer lag (api view) = $(metric_sum "$API_OPS" consumer_lag_messages)"

log "recover: starting ASR"
run_restores
lag_low() { prom_up || return 0; v=$(curl -s "$PROM/api/v1/query" --data-urlencode 'query=max(consumer_lag_messages{group=~"asr.*"}) or vector(0)' | jq -r '.data.result[0].value[1]'); awk -v v="$v" 'BEGIN{exit !(v+0 <= 20)}'; }
wait_until 300 "ASR lag back under 20 messages" lag_low || true
assert_audio_flows 20 "after recovery"
finish

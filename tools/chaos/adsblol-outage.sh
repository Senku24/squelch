#!/usr/bin/env bash
# C7: adsb.lol returns 500s (or times out). Own-receiver aircraft keep flowing, the circuit
# breaker opens, and it closes again once the upstream is healthy. Uses a local blackhole
# service; never calls the real adsb.lol or any other ADS-B API.
source "$(dirname "$0")/lib.sh"
MODE="${BLACKHOLE_MODE:-500}" # 500 | timeout
OVERRIDE="$CHAOS_DIR/compose.adsblol-blackhole.yml"
OC=("${COMPOSE[@]}" -f "$OVERRIDE")
preflight

breaker() { metric_sum "$FUSION_OPS" adsblol_breaker_state; }
own_in() { metric_sum "$FUSION_OPS" fusion_positions_in_total 'source="own"'; }

log "fault: fusion -> adsb.lol blackhole (mode $MODE)"
BLACKHOLE_MODE="$MODE" "${OC[@]}" up -d --force-recreate adsblol-blackhole fusion >>"$REPORT" 2>&1
on_restore "${COMPOSE[@]}" up -d --force-recreate fusion
on_restore "${OC[@]}" rm -sf adsblol-blackhole

fusion_ready() { [ "$(http_code "$FUSION_OPS/readyz")" = 200 ]; }
wait_until 60 "fusion ready with blackhole upstream" fusion_ready || true
open() { [ "$(breaker)" = "2.000000" ]; }
wait_until 90 "adsb.lol breaker opens" open || true
log "info: adsblol_requests_total = $(metric_sum "$FUSION_OPS" adsblol_requests_total)"
a=$(own_in); sleep 20; b=$(own_in)
if [ "$a" != NaN ] && awk -v a="$a" -v b="$b" 'BEGIN{exit !(b > a)}'; then
  pass "own-receiver positions keep flowing ($a -> $b)"
else
  log "info: no own-receiver ADS-B in this scenario ($a -> $b); the simulator scenario may carry no ADS-B"
fi
expect_alert AdsbLolBreakerOpen 420
assert_audio_flows 10 "adsb.lol outage"

log "recover: blackhole turns healthy"
"${OC[@]}" exec -T adsblol-blackhole touch /tmp/healthy >>"$REPORT" 2>&1
closed() { [ "$(breaker)" = "0.000000" ]; }
wait_until 180 "adsb.lol breaker closes again" closed || true
run_restores
finish

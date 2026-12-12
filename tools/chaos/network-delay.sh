#!/usr/bin/env bash
# Network delay on the receiver uplink (or any service) with tc netem, applied from a
# netshoot sidecar in the target's network namespace (no NET_ADMIN on our images).
# Audio must keep flowing; late frames are re-anchored by the relay.
source "$(dirname "$0")/lib.sh"
TARGET="${DELAY_TARGET:-simulator}"
DELAY="${DELAY:-300ms}"
JITTER="${JITTER:-100ms}"
LOSS="${LOSS:-0.5%}"
DURATION="${DURATION_SECONDS:-90}"
NETSHOOT="${NETSHOOT_IMAGE:-nicolaka/netshoot:v0.14}"
preflight

cid=$(container_id "$TARGET")
[ -n "$cid" ] || { fail "service $TARGET is not running"; finish; exit 1; }
tc() { docker run --rm --net "container:$cid" --cap-add NET_ADMIN "$NETSHOOT" tc "$@"; }
late_before=$(metric_sum "$RELAY_OPS" relay_late_frames_total)

log "fault: netem delay $DELAY ±$JITTER loss $LOSS on $TARGET for ${DURATION} s"
if ! tc qdisc add dev eth0 root netem delay "$DELAY" "$JITTER" distribution normal loss "$LOSS" >>"$REPORT" 2>&1; then
  skip "could not apply tc netem (docker cannot run $NETSHOOT with NET_ADMIN here)"
  finish; exit 0
fi
on_restore docker run --rm --net "container:$cid" --cap-add NET_ADMIN "$NETSHOOT" tc qdisc del dev eth0 root

assert_audio_flows "$DURATION" "netem on $TARGET"
expect_no_alert AudioStalled
run_restores
late_after=$(metric_sum "$RELAY_OPS" relay_late_frames_total)
log "info: relay_late_frames_total $late_before -> $late_after"
assert_audio_flows 20 "after removing netem"
finish

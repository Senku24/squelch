#!/usr/bin/env bash
# C2 / WP15 acceptance "receiver drop": the fake receiver disconnects. The feed goes off air
# within 60 s, FeedOffline fires (2 min), and the feed is live again after reconnect.
source "$(dirname "$0")/lib.sh"
RECEIVER="${RECEIVER_SERVICE:-simulator}"
OUTAGE="${OUTAGE_SECONDS:-200}"
preflight

offline() { [ "$(metric_sum "$INGEST_OPS" feed_state "feed=\"$FEED\".*state=\"offline\"")" = "1.000000" ]; }
live() { [ "$(metric_sum "$INGEST_OPS" feed_state "feed=\"$FEED\".*state=\"live\"")" = "1.000000" ]; }
before_backfill=$(metric_sum "$INGEST_OPS" ingest_backfill_requests_total)

log "fault: stopping $RECEIVER (edge disconnect) for ${OUTAGE} s"
t0=$SECONDS
"${COMPOSE[@]}" stop "$RECEIVER" >>"$REPORT" 2>&1
on_restore "${COMPOSE[@]}" start "$RECEIVER"

wait_until 60 "feed $FEED reported offline within 60 s" offline || true
expect_alert FeedOffline 200
expect_no_alert AudioStalled
rest=$((OUTAGE - (SECONDS - t0)))
(( rest > 0 )) && sleep "$rest"

log "recover: starting $RECEIVER"
run_restores
wait_until 90 "feed $FEED live again" live || true
after_backfill=$(metric_sum "$INGEST_OPS" ingest_backfill_requests_total)
log "info: backfill requests $before_backfill -> $after_backfill (the simulator may not keep a ring buffer)"
STREAM_URL=""
assert_audio_flows 20 "after reconnect"
finish

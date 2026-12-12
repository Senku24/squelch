#!/usr/bin/env bash
# Shared helpers for the chaos scenarios. Source it; don't run it.
# Requires: docker compose, curl, jq. Talks only to our local stack.
set -euo pipefail

CHAOS_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$CHAOS_DIR/../.." && pwd)"
COMPOSE_FILE="${COMPOSE_FILE:-$ROOT/infra/docker-compose.yml}"
COMPOSE=(docker compose -f "$COMPOSE_FILE")

API="${SQUELCH_API_URL:-http://localhost:8080}"
PROM="${PROM_URL:-http://localhost:9090}"
FEED="${CHAOS_FEED:-0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b}" # dev seed SFO Tower
INGEST_OPS="${INGEST_OPS:-http://localhost:9111}"
RELAY_OPS="${RELAY_OPS:-http://localhost:9112}"
API_OPS="${API_OPS:-http://localhost:9113}"
FUSION_OPS="${FUSION_OPS:-http://localhost:9114}"
# Alerts are checked when Prometheus answers (compose profile "observability"). Set
# CHAOS_REQUIRE_ALERTS=1 to fail instead of skipping when it does not (WP15 acceptance run).
CHAOS_REQUIRE_ALERTS="${CHAOS_REQUIRE_ALERTS:-0}"
REPORT_DIR="${CHAOS_REPORT_DIR:-$ROOT/.chaos}"

PASSES=0
FAILS=0
SKIPS=0
SCENARIO="${SCENARIO:-$(basename "${0%.sh}")}"
mkdir -p "$REPORT_DIR"
REPORT="$REPORT_DIR/$SCENARIO.log"
: >"$REPORT"

for bin in docker curl jq; do
  command -v "$bin" >/dev/null || { echo "chaos: $bin is required" >&2; exit 2; }
done

ts() { date -u +%H:%M:%S; }
log() { echo "[$(ts)] $*" | tee -a "$REPORT"; }
pass() { PASSES=$((PASSES + 1)); log "PASS  $*"; }
fail() { FAILS=$((FAILS + 1)); log "FAIL  $*"; }
skip() { SKIPS=$((SKIPS + 1)); log "SKIP  $*"; }

finish() {
  log "$SCENARIO: $PASSES passed, $FAILS failed, $SKIPS skipped"
  [ "$FAILS" -eq 0 ]
}

# wait_until <timeout_s> <description> <command...>: polls every 2 s.
wait_until() {
  local timeout=$1 desc=$2
  shift 2
  local start=$SECONDS
  while (( SECONDS - start < timeout )); do
    if "$@" >/dev/null 2>&1; then
      pass "$desc (after $((SECONDS - start)) s)"
      return 0
    fi
    sleep 2
  done
  fail "$desc (not within ${timeout} s)"
  return 1
}

service_exists() { "${COMPOSE[@]}" config --services 2>/dev/null | grep -qx "$1"; }
services_matching() { "${COMPOSE[@]}" config --services 2>/dev/null | grep -E "$1" || true; }
container_id() { "${COMPOSE[@]}" ps -q "$1"; }

http_code() { curl -s -o /dev/null -w '%{http_code}' --max-time "${2:-5}" "$1" || echo 000; }

# metric_sum <ops_url> <metric> [label filter regex]: sums samples from /metrics.
metric_sum() {
  local url=$1 name=$2 filter=${3:-}
  { curl -s --max-time 5 "$url/metrics" || true; } | awk -v n="$name" -v f="$filter" '
    $0 ~ "^"n"[{ ]" { if (f == "" || $0 ~ f) { s += $NF; found = 1 } }
    END { if (found) printf "%.6f\n", s; else print "NaN" }'
}

# --- Audio checks -------------------------------------------------------------------------
STREAM_URL=""
get_stream_url() {
  local tok body
  tok=$(curl -fsS --max-time 10 -X POST "$API/v1/session" -H 'Content-Type: application/json' \
    -d "{\"device_id\":\"chaos-$RANDOM$RANDOM\",\"storefront\":\"US\"}" | jq -r .access_token)
  body=$(curl -fsS --max-time 10 -H "Authorization: Bearer $tok" "$API/v1/feeds/$FEED/stream")
  STREAM_URL=$(jq -r .url <<<"$body")
  [ -n "$STREAM_URL" ] && [ "$STREAM_URL" != null ]
}

# latest_msn: newest segment in the media playlist (continuing request, works for d60 and rt).
latest_msn() {
  { curl -s --max-time 8 "$STREAM_URL" || true; } | grep -Eo '^[a-z]+/[0-9]+\.m4s$' | sed -E 's#.*/([0-9]+)\.m4s#\1#' | sort -n | tail -1 || true
}

# assert_audio_flows <seconds> <label>: the playlist must advance throughout the window
# (one 2 s segment per 2 s; we require progress in every 10 s slice).
assert_audio_flows() {
  local secs=$1 label=$2 prev cur slices=0 stalled=0
  if [ -z "$STREAM_URL" ]; then
    get_stream_url || { fail "$label: could not get a stream URL before the fault"; return 1; }
  fi
  prev=$(latest_msn || true)
  local end=$((SECONDS + secs))
  while (( SECONDS < end )); do
    sleep 10
    cur=$(latest_msn || true)
    slices=$((slices + 1))
    if [ -z "$cur" ] || [ -z "$prev" ] || (( cur <= prev )); then
      stalled=$((stalled + 1))
      log "      audio slice $slices: no progress (msn ${prev:-?} -> ${cur:-?})"
    fi
    prev=${cur:-$prev}
  done
  if (( stalled == 0 )); then
    pass "$label: audio kept flowing for ${secs} s ($slices slices)"
  else
    fail "$label: audio stalled in $stalled of $slices 10 s slices"
  fi
}

# --- Alerts -------------------------------------------------------------------------------
prom_up() { [ "$(http_code "$PROM/-/ready")" = 200 ]; }

alert_state() { # prints firing|pending|inactive
  curl -s --max-time 5 "$PROM/api/v1/alerts" |
    jq -r --arg n "$1" '[.data.alerts[] | select(.labels.alertname == $n) | .state] | if index("firing") then "firing" elif index("pending") then "pending" else "inactive" end'
}

_alert_is_firing() { [ "$(alert_state "$1")" = firing ]; }

# expect_alert <name> <timeout_s>
expect_alert() {
  if ! prom_up; then
    if [ "$CHAOS_REQUIRE_ALERTS" = 1 ]; then fail "alert $1: Prometheus not reachable at $PROM"; else skip "alert $1 (Prometheus not running; start the observability profile)"; fi
    return 0
  fi
  wait_until "$2" "alert $1 fires" _alert_is_firing "$1" || true
}

# expect_no_alert <name>: must not be firing now.
expect_no_alert() {
  if ! prom_up; then skip "alert $1 stays quiet (Prometheus not running)"; return 0; fi
  if [ "$(alert_state "$1")" = firing ]; then fail "alert $1 is firing but must not be"; else pass "alert $1 is quiet"; fi
}

# --- Faults with guaranteed restore -------------------------------------------------------
RESTORE_CMDS=()
on_restore() { RESTORE_CMDS+=("$*"); }
run_restores() {
  local i
  for ((i = ${#RESTORE_CMDS[@]} - 1; i >= 0; i--)); do
    log "restore: ${RESTORE_CMDS[$i]}"
    eval "${RESTORE_CMDS[$i]}" >>"$REPORT" 2>&1 || log "restore failed: ${RESTORE_CMDS[$i]}"
  done
  RESTORE_CMDS=()
}
trap run_restores EXIT INT TERM

preflight() {
  log "scenario $SCENARIO (feed $FEED, api $API)"
  [ "$(http_code "$RELAY_OPS/readyz")" = 200 ] || { fail "preflight: relay not ready ($RELAY_OPS/readyz); run make dev"; finish; exit 1; }
  get_stream_url || { fail "preflight: no stream grant for $FEED"; finish; exit 1; }
  local a b
  a=$(latest_msn || true); sleep 5; b=$(latest_msn || true)
  if [ -n "$a" ] && [ -n "$b" ] && (( b > a )); then pass "preflight: audio flowing (msn $a -> $b)"; else fail "preflight: audio not flowing before the fault (msn ${a:-?} -> ${b:-?}); is the simulator running?"; finish; exit 1; fi
}

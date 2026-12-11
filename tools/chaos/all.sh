#!/usr/bin/env bash
# Runs the WP15 acceptance chaos set in order and summarises. The acceptance check is:
# "SLO alerts fire in a chaos test (receiver drop, ASR lag, Redpanda down while audio continues)".
# Usage: tools/chaos/all.sh [scenario ...]   (default: the acceptance set)
set -uo pipefail
dir="$(cd "$(dirname "$0")" && pwd)"
scenarios=("$@")
[ ${#scenarios[@]} -eq 0 ] && scenarios=(receiver-drop asr-down redpanda-down adsblol-outage postgres-down redis-down network-delay)
failed=()
for s in "${scenarios[@]}"; do
  echo "=== $s"
  if ! "$dir/$s.sh"; then failed+=("$s"); fi
  sleep "${CHAOS_SETTLE_SECONDS:-30}" # let the stack settle between faults
done
echo
if [ ${#failed[@]} -eq 0 ]; then echo "chaos: all ${#scenarios[@]} scenarios passed"; else echo "chaos: FAILED: ${failed[*]}"; exit 1; fi

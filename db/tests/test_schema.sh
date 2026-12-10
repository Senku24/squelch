#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT_DIR"

psql_exec() {
  docker compose -f infra/docker-compose.yml exec -T postgres psql -U squelch -d squelch -v ON_ERROR_STOP=1 "$@"
}

echo "==> Running WP2 schema constraint & trigger tests"

# 1. Seed verification
us_live=$(psql_exec -tAc "SELECT count(*) FROM feed WHERE market = 'US' AND legal_status = 'live';")
ca_pending=$(psql_exec -tAc "SELECT count(*) FROM feed WHERE market = 'CA' AND legal_status = 'pending_legal';")
uk_in_feeds=$(psql_exec -tAc "SELECT count(*) FROM feed WHERE market IN ('UK', 'IN');")
uk_in_airports=$(psql_exec -tAc "SELECT count(*) FROM airport WHERE market IN ('UK', 'IN');")

if [ "$us_live" -lt 5 ]; then
  echo "FAIL: expected >= 5 US live feeds, got $us_live" >&2
  exit 1
fi
if [ "$ca_pending" -lt 1 ]; then
  echo "FAIL: expected >= 1 CA pending_legal feed, got $ca_pending" >&2
  exit 1
fi
if [ "$uk_in_feeds" -ne 0 ]; then
  echo "FAIL: expected 0 UK/IN feeds, got $uk_in_feeds" >&2
  exit 1
fi
if [ "$uk_in_airports" -lt 3 ]; then
  echo "FAIL: expected >= 3 UK/IN airports (EGLL, VABB, VIDP), got $uk_in_airports" >&2
  exit 1
fi
echo "PASS: Seed counts verified (US live=$us_live, CA pending=$ca_pending, UK/IN feeds=$uk_in_feeds, UK/IN airports=$uk_in_airports)"

# 2. Check constraint: inserting feed with market='UK' or 'IN' must fail
for m in UK IN; do
  if psql_exec -c "
    INSERT INTO feed (id, facility_id, kind, label, frequency_khz, market, legal_status)
    VALUES ('99999999-0000-7000-8000-000000000001', '10000000-0000-7000-8000-000000000001', 'tower', 'Illegal $m', 120000, '$m', 'live');
  " 2>/tmp/db_test_err; then
    echo "FAIL: Inserting feed with market=$m succeeded unexpectedly" >&2
    exit 1
  fi
  if ! grep -q "feed_market_audio_allowed" /tmp/db_test_err; then
    echo "FAIL: Expected feed_market_audio_allowed violation for $m, got:" >&2
    cat /tmp/db_test_err >&2
    exit 1
  fi
  echo "PASS: feed_market_audio_allowed blocked market=$m"
done

# 3. Immutability trigger on closed transmission
psql_exec -c "
  DELETE FROM transmission WHERE id = 'test_tx_immutable_01';
  INSERT INTO transmission (id, feed_id, start_ts, end_ts, audio_uri, trace_id, source)
  VALUES ('test_tx_immutable_01', '0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b', now() - interval '10 seconds', now(), 'audio/test.ogg', 'trace-test', 'live');
" >/dev/null

if psql_exec -c "UPDATE transmission SET audio_uri = 'audio/tampered.ogg' WHERE id = 'test_tx_immutable_01';" 2>/tmp/db_test_err; then
  echo "FAIL: Updating closed transmission succeeded unexpectedly" >&2
  exit 1
fi
if ! grep -q "is closed and immutable" /tmp/db_test_err; then
  echo "FAIL: Expected immutability trigger error, got:" >&2
  cat /tmp/db_test_err >&2
  exit 1
fi
psql_exec -c "DELETE FROM transmission WHERE id = 'test_tx_immutable_01';" >/dev/null
echo "PASS: transmission_immutable_trg blocked update on closed transmission"

# 4. Event forward-only status trigger & high-severity reviewer check
psql_exec -c "
  DELETE FROM event WHERE dedupe_key = 'test:forward:01';
  INSERT INTO event (id, type, severity, dedupe_key, status, title, summary, airport_icao, detected_at)
  VALUES ('99999999-0000-7000-8000-000000000010', 'go_around', 'medium', 'test:forward:01', 'candidate', 'Test go around', 'Test summary', 'KSFO', now());
  UPDATE event SET status = 'confirmed' WHERE dedupe_key = 'test:forward:01';
" >/dev/null

if psql_exec -c "UPDATE event SET status = 'candidate' WHERE dedupe_key = 'test:forward:01';" 2>/tmp/db_test_err; then
  echo "FAIL: Moving event backwards from confirmed to candidate succeeded unexpectedly" >&2
  exit 1
fi
if ! grep -q "cannot move from confirmed to candidate" /tmp/db_test_err; then
  echo "FAIL: Expected forward-only error, got:" >&2
  cat /tmp/db_test_err >&2
  exit 1
fi

psql_exec -c "UPDATE event SET status = 'published', published_at = now() WHERE dedupe_key = 'test:forward:01';" >/dev/null
if psql_exec -c "UPDATE event SET status = 'confirmed' WHERE dedupe_key = 'test:forward:01';" 2>/tmp/db_test_err; then
  echo "FAIL: Moving event backwards from published to confirmed succeeded unexpectedly" >&2
  exit 1
fi

# High-severity event cannot become confirmed without reviewed_by
psql_exec -c "
  DELETE FROM event WHERE dedupe_key = 'test:highsev:01';
  INSERT INTO event (id, type, severity, dedupe_key, status, title, summary, airport_icao, detected_at)
  VALUES ('99999999-0000-7000-8000-000000000011', 'emergency', 'high', 'test:highsev:01', 'candidate', 'Test mayday', 'Test summary', 'KSFO', now());
" >/dev/null
if psql_exec -c "UPDATE event SET status = 'confirmed' WHERE dedupe_key = 'test:highsev:01';" 2>/tmp/db_test_err; then
  echo "FAIL: Confirming high severity event without reviewed_by succeeded unexpectedly" >&2
  exit 1
fi

psql_exec -c "DELETE FROM event WHERE dedupe_key IN ('test:forward:01', 'test:highsev:01');" >/dev/null
echo "PASS: event_forward_only_trg and high-severity reviewer check verified"
echo "ALL WP2 DB TESTS PASSED"

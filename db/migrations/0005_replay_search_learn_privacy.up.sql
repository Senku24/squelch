-- WP9 replay, clips and retention; WP12 search, airport requests, Learn ATC and logbook;
-- WP15 privacy. Additive only: no existing constraint is relaxed.

-- ---------- clips (WP9) ----------
-- Render state for the clip worker. A ready clip always has its audio object.
ALTER TABLE clip ADD COLUMN IF NOT EXISTS status text NOT NULL DEFAULT 'pending'
  CHECK (status IN ('pending', 'rendering', 'ready', 'failed'));
ALTER TABLE clip ADD COLUMN IF NOT EXISTS with_video boolean NOT NULL DEFAULT false;
ALTER TABLE clip ADD COLUMN IF NOT EXISTS request_hash text;          -- Idempotency-Key body hash
ALTER TABLE clip ADD COLUMN IF NOT EXISTS attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0);
ALTER TABLE clip ADD COLUMN IF NOT EXISTS locked_until timestamptz;   -- worker lease while rendering
ALTER TABLE clip ADD COLUMN IF NOT EXISTS error text;
ALTER TABLE clip ADD COLUMN IF NOT EXISTS rendered_at timestamptz;
ALTER TABLE clip ADD CONSTRAINT clip_ready_has_audio CHECK (status <> 'ready' OR audio_uri IS NOT NULL);
CREATE INDEX IF NOT EXISTS clip_queue ON clip (created_at) WHERE status IN ('pending', 'rendering');
CREATE INDEX IF NOT EXISTS clip_expires ON clip (expires_at);
CREATE INDEX IF NOT EXISTS clip_user ON clip (user_id, created_at DESC);

-- ---------- retention (WP9) ----------
-- Keyset watermark per retention job: every row ordered before (watermark_ts, watermark_id)
-- has been processed (e.g. transmission audio objects deleted). Closed transmissions are
-- immutable, so audio retention records progress here instead of updating the rows.
-- Audio retention walks transmissions in (start_ts, id) order across feeds.
CREATE INDEX IF NOT EXISTS transmission_start_id ON transmission (start_ts, id);

CREATE TABLE IF NOT EXISTS retention_state (
  kind         text PRIMARY KEY,
  watermark_ts timestamptz NOT NULL,
  watermark_id text NOT NULL DEFAULT '',
  updated_at   timestamptz NOT NULL DEFAULT now()
);

-- Positions: 30 days raw (existing retention policy), then this 1-minute downsample. The
-- refresh window (3 days) stays well inside the raw retention so dropping raw chunks never
-- erases materialised minutes. Blocked aircraft are never in the raw table, so never here.
CREATE MATERIALIZED VIEW IF NOT EXISTS aircraft_position_1m
WITH (timescaledb.continuous, timescaledb.materialized_only = true) AS
SELECT icao24,
       time_bucket(interval '1 minute', ts) AS bucket,
       last(lat, ts)       AS lat,
       last(lon, ts)       AS lon,
       last(alt_ft, ts)    AS alt_ft,
       avg(gs_kt)          AS gs_kt,
       last(track_deg, ts) AS track_deg,
       last(on_ground, ts) AS on_ground,
       last(callsign, ts)  AS callsign,
       last(phase, ts)     AS phase,
       count(*)            AS samples
FROM aircraft_position
GROUP BY icao24, bucket
WITH NO DATA;
SELECT add_continuous_aggregate_policy('aircraft_position_1m',
  start_offset => interval '3 days', end_offset => interval '2 minutes', schedule_interval => interval '15 minutes');
SELECT add_retention_policy('aircraft_position_1m', interval '400 days');

-- ---------- search (WP12) ----------
CREATE INDEX IF NOT EXISTS facility_name_trgm ON facility USING gin ((ident || ' ' || name) gin_trgm_ops);
CREATE INDEX IF NOT EXISTS airport_iata ON airport (iata) WHERE iata IS NOT NULL;
CREATE INDEX IF NOT EXISTS aircraft_registration_upper ON aircraft (upper(registration)) WHERE registration IS NOT NULL;

-- Airline telephony (data/telephony.csv): flight numbers map to callsigns (UA 574 -> UAL574).
CREATE TABLE IF NOT EXISTS airline (
  icao      text PRIMARY KEY CHECK (icao ~ '^[A-Z]{3}$'),
  iata      text CHECK (iata IS NULL OR iata ~ '^[A-Z0-9]{2}$'),
  telephony text NOT NULL CHECK (telephony <> ''),
  country   text NOT NULL
);
CREATE INDEX IF NOT EXISTS airline_iata ON airline (iata) WHERE iata IS NOT NULL;
CREATE INDEX IF NOT EXISTS airline_telephony ON airline (telephony);

CREATE INDEX IF NOT EXISTS airport_request_airport ON airport_request (airport_icao);

-- ---------- Learn ATC and logbook (WP12) ----------
CREATE INDEX IF NOT EXISTS lesson_edition_track ON lesson (edition, track, ordinal);

-- Stamp definitions (content/stamps.yaml); awards stay in stamp_award.
CREATE TABLE IF NOT EXISTS stamp_def (
  id          text PRIMARY KEY CHECK (id ~ '^[a-z0-9_]+$'),
  title       text NOT NULL,
  description text NOT NULL,
  ordinal     integer NOT NULL
);

-- IANA time zone the app reported with the session (streaks and Night owl use local days).
ALTER TABLE listening_session ADD COLUMN IF NOT EXISTS tz text CHECK (tz IS NULL OR char_length(tz) <= 64);
CREATE INDEX IF NOT EXISTS listening_session_user ON listening_session (user_id, started_at DESC);
CREATE INDEX IF NOT EXISTS listening_session_feed ON listening_session (feed_id, started_at);

-- ---------- privacy (WP15) ----------
CREATE INDEX IF NOT EXISTS stamp_award_user ON stamp_award (user_id);
CREATE INDEX IF NOT EXISTS push_ledger_user ON push_ledger (user_id);

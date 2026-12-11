-- Squelch starting schema: Postgres 18 + TimescaleDB.
-- Convert to db/migrations/0001_init.up.sql. Keep every constraint; they encode legal and product rules.

CREATE EXTENSION IF NOT EXISTS timescaledb;
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE EXTENSION IF NOT EXISTS citext;

-- ---------- enums ----------
CREATE TYPE market AS ENUM ('US', 'CA', 'UK', 'IN');
CREATE TYPE feed_kind AS ENUM ('clearance', 'ground', 'tower', 'approach', 'departure', 'atis', 'center', 'ramp', 'other');
CREATE TYPE legal_status AS ENUM ('live', 'pending_legal', 'disabled');
CREATE TYPE receiver_status AS ENUM ('provisioned', 'active', 'revoked');
CREATE TYPE tx_source AS ENUM ('live', 'backfill');
CREATE TYPE speaker_role AS ENUM ('atc', 'pilot', 'unknown');
CREATE TYPE event_status AS ENUM ('candidate', 'confirmed', 'published', 'rejected');
CREATE TYPE severity AS ENUM ('low', 'medium', 'high');
CREATE TYPE store AS ENUM ('app_store', 'play_store', 'promotional');
CREATE TYPE entitlement_status AS ENUM ('trial', 'active', 'grace', 'expired', 'refunded');
CREATE TYPE tier AS ENUM ('free', 'premium');
CREATE TYPE facility_kind AS ENUM ('airport', 'tracon', 'artcc', 'acc');

-- ---------- geography and facilities ----------
CREATE TABLE airport (
  icao          text PRIMARY KEY CHECK (icao ~ '^[A-Z0-9]{3,4}$'),
  iata          text CHECK (iata IS NULL OR iata ~ '^[A-Z0-9]{3}$'),
  name          text NOT NULL,
  city          text NOT NULL,
  market        market NOT NULL,
  lat           double precision NOT NULL,
  lon           double precision NOT NULL,
  elevation_ft  integer,
  has_detailed_map boolean NOT NULL DEFAULT false,
  created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX airport_name_trgm ON airport USING gin ((name || ' ' || city || ' ' || coalesce(iata, '') || ' ' || icao) gin_trgm_ops);
CREATE INDEX airport_iata ON airport (iata) WHERE iata IS NOT NULL; -- (0005)

CREATE TABLE facility (
  id            uuid PRIMARY KEY,
  kind          facility_kind NOT NULL,
  ident         text NOT NULL,              -- e.g. KSFO, NCT, ZOA
  name          text NOT NULL,              -- e.g. NorCal Approach
  airport_icao  text REFERENCES airport(icao),
  market        market NOT NULL,
  geometry_geojson jsonb,                   -- polygons with altitude bands for AutoSwitch
  UNIQUE (kind, ident)
);
CREATE INDEX facility_name_trgm ON facility USING gin ((ident || ' ' || name) gin_trgm_ops); -- (0005)

CREATE TABLE receiver (
  id               uuid PRIMARY KEY,
  site_name        text NOT NULL,
  cert_fingerprint text NOT NULL UNIQUE,
  status           receiver_status NOT NULL DEFAULT 'provisioned',
  last_seen_at     timestamptz,
  lat              double precision,
  lon              double precision,
  created_at       timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE feed (
  id             uuid PRIMARY KEY,
  facility_id    uuid NOT NULL REFERENCES facility(id),
  kind           feed_kind NOT NULL,
  label          text NOT NULL,             -- e.g. "SFO Tower"
  frequency_khz  integer NOT NULL CHECK (frequency_khz BETWEEN 118000 AND 136990),
  receiver_id    uuid REFERENCES receiver(id),
  market         market NOT NULL,
  legal_status   legal_status NOT NULL DEFAULT 'pending_legal',
  kill_reason    text,
  created_at     timestamptz NOT NULL DEFAULT now(),
  -- LEGAL RULE: no audio feeds may exist for UK or India facilities.
  CONSTRAINT feed_market_audio_allowed CHECK (market IN ('US', 'CA')),
  -- Canada stays pending until counsel sign-off; enforced again in admin code.
  CONSTRAINT feed_disabled_has_reason CHECK (legal_status <> 'disabled' OR kill_reason IS NOT NULL),
  UNIQUE (receiver_id, frequency_khz)
);

CREATE TABLE feed_status (
  feed_id         uuid PRIMARY KEY REFERENCES feed(id),
  state           text NOT NULL CHECK (state IN ('live', 'degraded', 'offline')),
  last_packet_at  timestamptz,
  squelch_duty    real,
  snr_db          real,
  updated_at      timestamptz NOT NULL DEFAULT now()
);

-- ---------- audio ----------
CREATE TABLE transmission (
  id          text PRIMARY KEY,               -- hex(sha256(feed_id || start_ts_ms))[0:32]
  feed_id     uuid NOT NULL REFERENCES feed(id),
  start_ts    timestamptz NOT NULL,
  end_ts      timestamptz,
  audio_uri   text,
  trace_id    text NOT NULL,
  source      tx_source NOT NULL DEFAULT 'live',
  clock_offset_ms integer NOT NULL DEFAULT 0,   -- receiver clock offset the times were corrected by (0002)
  frames      integer NOT NULL DEFAULT 0 CHECK (frames >= 0), -- 20 ms Opus frames (0002)
  created_at  timestamptz NOT NULL DEFAULT now(),
  CHECK (end_ts IS NULL OR end_ts >= start_ts),
  CHECK (end_ts IS NULL OR end_ts - start_ts <= interval '120 seconds')
);
CREATE INDEX transmission_feed_time ON transmission (feed_id, start_ts DESC);
CREATE INDEX transmission_start_id ON transmission (start_ts, id); -- (0005) audio retention walk

CREATE FUNCTION transmission_immutable() RETURNS trigger AS $$
BEGIN
  IF OLD.end_ts IS NOT NULL THEN
    RAISE EXCEPTION 'transmission % is closed and immutable', OLD.id;
  END IF;
  RETURN NEW;
END $$ LANGUAGE plpgsql;
CREATE TRIGGER transmission_immutable_trg BEFORE UPDATE ON transmission
  FOR EACH ROW EXECUTE FUNCTION transmission_immutable();

CREATE TABLE transcript (
  transmission_id text NOT NULL REFERENCES transmission(id) ON DELETE CASCADE,
  model_version   text NOT NULL,
  model_rank      integer NOT NULL DEFAULT 0,  -- higher wins when serving
  text            text NOT NULL,
  words           jsonb NOT NULL,              -- [{w, t0_ms, t1_ms, conf}]
  speaker_role    speaker_role NOT NULL DEFAULT 'unknown',
  callsigns       text[] NOT NULL DEFAULT '{}',
  confidence      real NOT NULL,
  created_at      timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (transmission_id, model_version)
);
CREATE INDEX transcript_callsigns ON transcript USING gin (callsigns);

-- ---------- positions ----------
CREATE TABLE aircraft_position (
  icao24     text NOT NULL CHECK (icao24 ~ '^[0-9a-f]{6}$'),
  ts         timestamptz NOT NULL,
  lat        double precision NOT NULL,
  lon        double precision NOT NULL,
  alt_ft     integer,
  gs_kt      real,
  track_deg  real,
  vrate_fpm  integer,
  squawk     text,
  callsign   text,
  on_ground  boolean NOT NULL DEFAULT false,
  phase      text CHECK (phase IN ('ground','takeoff','climb','cruise','descent','approach','landing','unknown')),
  source     text NOT NULL CHECK (source IN ('own', 'adsblol')),
  PRIMARY KEY (icao24, ts)
);
SELECT create_hypertable('aircraft_position', 'ts', chunk_time_interval => interval '1 hour');
CREATE INDEX aircraft_position_callsign_ts ON aircraft_position (callsign, ts DESC);

CREATE TABLE aircraft (
  icao24        text PRIMARY KEY,
  registration  text,
  type_code     text,          -- e.g. B738
  operator_icao text,
  category      text           -- light, narrowbody, widebody, heavy, helicopter
);
CREATE INDEX aircraft_registration_upper ON aircraft (upper(registration)) WHERE registration IS NOT NULL; -- (0005)

CREATE TABLE blocked_aircraft (
  id         uuid PRIMARY KEY,
  icao24     text,
  registration text,
  source     text NOT NULL CHECK (source IN ('ladd', 'owner_request', 'privacy_request')),
  created_at timestamptz NOT NULL DEFAULT now(),
  CHECK (icao24 IS NOT NULL OR registration IS NOT NULL)
);
CREATE UNIQUE INDEX blocked_aircraft_icao ON blocked_aircraft (icao24) WHERE icao24 IS NOT NULL;
CREATE UNIQUE INDEX blocked_aircraft_reg ON blocked_aircraft (registration) WHERE registration IS NOT NULL;

CREATE TABLE attribution (
  transmission_id text NOT NULL REFERENCES transmission(id) ON DELETE CASCADE,
  model_version   text NOT NULL,
  icao24          text,                      -- NULL when unsure: never show a wrong highlight
  score           real NOT NULL CHECK (score BETWEEN 0 AND 1),
  margin          real,
  method          text NOT NULL,
  created_at      timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (transmission_id, model_version)
);

-- ---------- events ----------
CREATE TABLE event (
  id            uuid PRIMARY KEY,
  type          text NOT NULL,
  severity      severity NOT NULL,
  dedupe_key    text NOT NULL UNIQUE,
  status        event_status NOT NULL DEFAULT 'candidate',
  title         text CHECK (char_length(title) <= 70),
  summary       text CHECK (char_length(summary) <= 140),
  icao24        text,
  feed_id       uuid REFERENCES feed(id),
  airport_icao  text REFERENCES airport(icao),
  detected_at   timestamptz NOT NULL,
  reviewed_by   uuid,
  published_at  timestamptz,
  view_count    bigint NOT NULL DEFAULT 0,
  CHECK (status <> 'published' OR published_at IS NOT NULL),
  CHECK (severity <> 'high' OR status IN ('candidate', 'rejected') OR reviewed_by IS NOT NULL)
);
CREATE INDEX event_published ON event (published_at DESC) WHERE status = 'published';

CREATE FUNCTION event_forward_only() RETURNS trigger AS $$
BEGIN
  IF OLD.status = NEW.status THEN RETURN NEW; END IF;
  IF (OLD.status = 'candidate' AND NEW.status IN ('confirmed', 'rejected'))
     OR (OLD.status = 'confirmed' AND NEW.status IN ('published', 'rejected')) THEN
    RETURN NEW;
  END IF;
  RAISE EXCEPTION 'event % cannot move from % to %', OLD.id, OLD.status, NEW.status;
END $$ LANGUAGE plpgsql;
CREATE TRIGGER event_forward_only_trg BEFORE UPDATE OF status ON event
  FOR EACH ROW EXECUTE FUNCTION event_forward_only();

CREATE TABLE event_transmission (
  event_id        uuid NOT NULL REFERENCES event(id) ON DELETE CASCADE,
  transmission_id text NOT NULL REFERENCES transmission(id) ON DELETE CASCADE,
  PRIMARY KEY (event_id, transmission_id)
);

CREATE TABLE review_decision (
  id          uuid PRIMARY KEY,
  event_id    uuid NOT NULL REFERENCES event(id),
  reviewer_id uuid NOT NULL,
  decision    text NOT NULL CHECK (decision IN ('confirm', 'reject')),
  note        text,
  created_at  timestamptz NOT NULL DEFAULT now()
);

-- ---------- users and billing ----------
CREATE TABLE app_user (
  id            uuid PRIMARY KEY,
  device_id     text NOT NULL UNIQUE,
  account_sub   text UNIQUE,                 -- Sign in with Apple/Google subject
  email         citext,
  market        market NOT NULL,
  home_feed_id  uuid REFERENCES feed(id),
  home_feed_changed_at timestamptz,
  revenuecat_app_user_id text UNIQUE,          -- (0003) when it differs from id
  deleted_at    timestamptz,
  created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE entitlement (
  id                      uuid PRIMARY KEY,
  user_id                 uuid NOT NULL REFERENCES app_user(id),
  product                 text NOT NULL CHECK (product IN ('monthly', 'annual', 'flight_pass', 'student_annual')),
  status                  entitlement_status NOT NULL,
  store                   store NOT NULL,
  original_transaction_id text NOT NULL,
  expires_at              timestamptz,
  last_event_at           timestamptz NOT NULL,
  trial_ends_at           timestamptz,               -- (0003)
  updated_at              timestamptz NOT NULL DEFAULT now(), -- (0003)
  will_renew              boolean NOT NULL DEFAULT true,     -- (0003) false after cancellation
  UNIQUE (store, original_transaction_id)
);
CREATE INDEX entitlement_user ON entitlement (user_id);

CREATE TABLE refresh_token (                 -- (0003) hashed, rotated; reuse revokes the family
  token_hash  bytea PRIMARY KEY CHECK (octet_length(token_hash) = 32),
  user_id     uuid NOT NULL REFERENCES app_user(id) ON DELETE CASCADE,
  family      uuid NOT NULL,
  expires_at  timestamptz NOT NULL,
  used_at     timestamptz,
  revoked_at  timestamptz,
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX refresh_token_user ON refresh_token (user_id);
CREATE INDEX refresh_token_family ON refresh_token (family);

CREATE TABLE store_event (
  event_id     text PRIMARY KEY,             -- RevenueCat event id
  payload      jsonb NOT NULL,
  received_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE usage_counter (
  user_id       uuid NOT NULL REFERENCES app_user(id),
  day           date NOT NULL,
  replays_used  integer NOT NULL DEFAULT 0 CHECK (replays_used BETWEEN 0 AND 3),
  PRIMARY KEY (user_id, day)
);

CREATE TABLE clip (
  id               uuid PRIMARY KEY,
  user_id          uuid NOT NULL REFERENCES app_user(id),
  feed_id          uuid NOT NULL REFERENCES feed(id),
  from_ts          timestamptz NOT NULL,
  to_ts            timestamptz NOT NULL,
  audio_uri        text,
  video_uri        text,
  share_slug       text NOT NULL UNIQUE,
  idempotency_key  text,
  expires_at       timestamptz NOT NULL,
  created_at       timestamptz NOT NULL DEFAULT now(),
  status           text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'rendering', 'ready', 'failed')), -- (0005)
  with_video       boolean NOT NULL DEFAULT false,      -- (0005)
  request_hash     text,                                -- (0005) Idempotency-Key body hash
  attempts         integer NOT NULL DEFAULT 0 CHECK (attempts >= 0), -- (0005)
  locked_until     timestamptz,                         -- (0005) worker lease while rendering
  error            text,                                -- (0005)
  rendered_at      timestamptz,                         -- (0005)
  CHECK (to_ts > from_ts AND to_ts - from_ts <= interval '5 minutes'),
  CONSTRAINT clip_ready_has_audio CHECK (status <> 'ready' OR audio_uri IS NOT NULL), -- (0005)
  UNIQUE (user_id, idempotency_key)
);
CREATE INDEX clip_queue ON clip (created_at) WHERE status IN ('pending', 'rendering'); -- (0005)
CREATE INDEX clip_expires ON clip (expires_at);                                        -- (0005)
CREATE INDEX clip_user ON clip (user_id, created_at DESC);                             -- (0005)

CREATE TABLE alert_subscription (
  id           uuid PRIMARY KEY,
  user_id      uuid NOT NULL REFERENCES app_user(id),
  scope_kind   text NOT NULL CHECK (scope_kind IN ('airport', 'feed', 'aircraft', 'event_type')),
  scope_value  text NOT NULL,
  min_severity severity NOT NULL DEFAULT 'high',
  include_banter boolean NOT NULL DEFAULT false,
  UNIQUE (user_id, scope_kind, scope_value)
);

CREATE TABLE push_token (
  user_id   uuid NOT NULL REFERENCES app_user(id),
  token     text NOT NULL,
  platform  text NOT NULL CHECK (platform IN ('ios', 'android')),
  quiet_start time, quiet_end time, tz text,
  PRIMARY KEY (user_id, token)
);

CREATE TABLE push_ledger (
  event_id  uuid NOT NULL REFERENCES event(id),
  user_id   uuid NOT NULL REFERENCES app_user(id),
  sent_at   timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (event_id, user_id)
);
CREATE INDEX push_ledger_user ON push_ledger (user_id); -- (0005)

CREATE TABLE airport_request (
  user_id      uuid NOT NULL REFERENCES app_user(id),
  airport_icao text NOT NULL,
  created_at   timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, airport_icao)
);
CREATE INDEX airport_request_airport ON airport_request (airport_icao); -- (0005)

-- (0005) Airline telephony (data/telephony.csv): flight numbers map to callsigns (UA 574 -> UAL574).
CREATE TABLE airline (
  icao      text PRIMARY KEY CHECK (icao ~ '^[A-Z]{3}$'),
  iata      text CHECK (iata IS NULL OR iata ~ '^[A-Z0-9]{2}$'),
  telephony text NOT NULL CHECK (telephony <> ''),
  country   text NOT NULL
);
CREATE INDEX airline_iata ON airline (iata) WHERE iata IS NOT NULL;
CREATE INDEX airline_telephony ON airline (telephony);

-- ---------- learn ATC and logbook ----------
CREATE TABLE lesson (
  id        text PRIMARY KEY,                -- from content/lessons/*.yaml
  edition   market NOT NULL,
  track     text NOT NULL,
  ordinal   integer NOT NULL,
  title     text NOT NULL,
  free      boolean NOT NULL DEFAULT false,
  content   jsonb NOT NULL
);
CREATE INDEX lesson_edition_track ON lesson (edition, track, ordinal); -- (0005)

CREATE TABLE lesson_progress (
  user_id    uuid NOT NULL REFERENCES app_user(id),
  lesson_id  text NOT NULL REFERENCES lesson(id),
  step       integer NOT NULL DEFAULT 0,
  completed_at timestamptz,
  PRIMARY KEY (user_id, lesson_id)
);

CREATE TABLE listening_session (
  id          uuid PRIMARY KEY,               -- client-generated, idempotent
  user_id     uuid NOT NULL REFERENCES app_user(id),
  feed_id     uuid REFERENCES feed(id),
  started_at  timestamptz NOT NULL,
  ended_at    timestamptz NOT NULL,
  tz          text CHECK (tz IS NULL OR char_length(tz) <= 64), -- (0005) IANA zone reported by the app
  CHECK (ended_at > started_at)
);
CREATE INDEX listening_session_user ON listening_session (user_id, started_at DESC); -- (0005)
CREATE INDEX listening_session_feed ON listening_session (feed_id, started_at);      -- (0005)

CREATE TABLE stamp_award (
  user_id    uuid NOT NULL REFERENCES app_user(id),
  stamp_id   text NOT NULL,                   -- from content/stamps.yaml
  awarded_at timestamptz NOT NULL DEFAULT now(),
  context    jsonb,
  PRIMARY KEY (user_id, stamp_id)
);
CREATE INDEX stamp_award_user ON stamp_award (user_id); -- (0005)

-- (0005) Stamp definitions loaded from content/stamps.yaml.
CREATE TABLE stamp_def (
  id          text PRIMARY KEY CHECK (id ~ '^[a-z0-9_]+$'),
  title       text NOT NULL,
  description text NOT NULL,
  ordinal     integer NOT NULL
);

-- ---------- platform ----------
CREATE TABLE flag (
  key        text PRIMARY KEY,
  value      jsonb NOT NULL,
  updated_by uuid,
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE audit_log (
  id         bigserial PRIMARY KEY,
  actor_id   uuid NOT NULL,
  action     text NOT NULL,                   -- e.g. feed.kill, feed.legal_status, flag.set
  target     text NOT NULL,
  before     jsonb,
  after      jsonb,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE outbox (
  id         bigserial PRIMARY KEY,
  topic      text NOT NULL,
  key        text NOT NULL,
  payload    jsonb NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  sent_at    timestamptz
);
CREATE INDEX outbox_unsent ON outbox (id) WHERE sent_at IS NULL;

-- (0005) Keyset watermark per retention job (closed transmissions are immutable, so audio
-- retention records its progress here instead of updating rows).
CREATE TABLE retention_state (
  kind         text PRIMARY KEY,
  watermark_ts timestamptz NOT NULL,
  watermark_id text NOT NULL DEFAULT '',
  updated_at   timestamptz NOT NULL DEFAULT now()
);

-- Row-level security for user-owned tables (app sets app.user_id per request).
ALTER TABLE clip ENABLE ROW LEVEL SECURITY;
CREATE POLICY clip_owner ON clip USING (user_id = current_setting('app.user_id', true)::uuid);
ALTER TABLE alert_subscription ENABLE ROW LEVEL SECURITY;
CREATE POLICY alert_owner ON alert_subscription USING (user_id = current_setting('app.user_id', true)::uuid);
ALTER TABLE lesson_progress ENABLE ROW LEVEL SECURITY;
CREATE POLICY lesson_owner ON lesson_progress USING (user_id = current_setting('app.user_id', true)::uuid);

-- Retention (TimescaleDB): raw positions 30 days, then the 1-minute downsample below (0005).
SELECT add_retention_policy('aircraft_position', interval '30 days');

CREATE MATERIALIZED VIEW aircraft_position_1m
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

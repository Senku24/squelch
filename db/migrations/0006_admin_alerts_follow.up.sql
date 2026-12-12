-- WP10/WP11 (API): admin principals for the audit trail, per-user alert preferences, the Canada
-- sign-off reference on feeds, and indexes for the review queue, the aircraft log and push tokens.
-- Additive only: the UK/IN feed ban (feed_market_audio_allowed) and every other constraint stay.

-- SSO principals (admin and reviewer). audit_log.actor_id, review_decision.reviewer_id and
-- event.reviewed_by hold admin_principal.id: a UUIDv5 of (issuer, subject), stable across logins.
CREATE TABLE IF NOT EXISTS admin_principal (
  id            uuid PRIMARY KEY,
  issuer        text NOT NULL,
  subject       text NOT NULL,
  email         citext,
  roles         text[] NOT NULL DEFAULT '{}',
  first_seen_at timestamptz NOT NULL DEFAULT now(),
  last_seen_at  timestamptz NOT NULL DEFAULT now(),
  UNIQUE (issuer, subject),
  CHECK (roles <@ ARRAY['admin', 'reviewer']::text[])
);

-- Alert preferences set with PUT /v1/alerts. The notifier reads daily_cap here (default: flag
-- daily_push_cap) and quiet hours here or on push_token (the API mirrors them onto every token).
CREATE TABLE IF NOT EXISTS alert_preference (
  user_id     uuid PRIMARY KEY REFERENCES app_user(id) ON DELETE CASCADE,
  daily_cap   smallint NOT NULL DEFAULT 5 CHECK (daily_cap BETWEEN 0 AND 20),
  quiet_start time,
  quiet_end   time,
  tz          text,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  CHECK ((quiet_start IS NULL) = (quiet_end IS NULL))
);
ALTER TABLE alert_preference ENABLE ROW LEVEL SECURITY;
DO $$ BEGIN
  CREATE POLICY alert_preference_owner ON alert_preference USING (user_id = current_setting('app.user_id', true)::uuid);
EXCEPTION WHEN duplicate_object THEN NULL; END $$;

-- Counsel sign-off reference recorded when a Canadian feed goes live (admin code requires it).
ALTER TABLE feed ADD COLUMN IF NOT EXISTS legal_signoff_ref text;

-- Review queue: high-severity candidates, oldest first.
CREATE INDEX IF NOT EXISTS event_high_severity_queue ON event (detected_at) WHERE status IN ('candidate', 'confirmed') AND severity = 'high';
-- Home feed "top replays" and recency scans over published events.
CREATE INDEX IF NOT EXISTS event_published_views ON event (view_count DESC) WHERE status = 'published';
-- Aircraft log: transmissions attributed to one aircraft.
CREATE INDEX IF NOT EXISTS attribution_icao24 ON attribution (icao24, created_at DESC) WHERE icao24 IS NOT NULL;
-- A push token moves between accounts on sign-in/reinstall: found by token alone.
CREATE INDEX IF NOT EXISTS push_token_token ON push_token (token);

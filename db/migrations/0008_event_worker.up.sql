-- WP10 event worker: candidate merging, classifier bookkeeping, replay window, the outbox payload
-- builder shared with the API's review endpoints, and the auto-publish flag. Additive only.

ALTER TABLE event ADD COLUMN IF NOT EXISTS quote text CHECK (char_length(quote) <= 200);
ALTER TABLE event ADD COLUMN IF NOT EXISTS callsign text;                 -- as broadcast (normalised), merge key
ALTER TABLE event ADD COLUMN IF NOT EXISTS rules text[] NOT NULL DEFAULT '{}';  -- rule ids that fired
ALTER TABLE event ADD COLUMN IF NOT EXISTS rule_confidence real NOT NULL DEFAULT 0;
ALTER TABLE event ADD COLUMN IF NOT EXISTS last_signal_at timestamptz;    -- latest merged signal (incident window)
ALTER TABLE event ADD COLUMN IF NOT EXISTS replay_from timestamptz;
ALTER TABLE event ADD COLUMN IF NOT EXISTS replay_to timestamptz;
ALTER TABLE event ADD COLUMN IF NOT EXISTS classified_at timestamptz;     -- set once by the classifier stage
ALTER TABLE event ADD COLUMN IF NOT EXISTS classify_attempts integer NOT NULL DEFAULT 0 CHECK (classify_attempts >= 0);
ALTER TABLE event ADD COLUMN IF NOT EXISTS classifier text;               -- 'llm:<model>' | 'rules'
ALTER TABLE event ADD COLUMN IF NOT EXISTS llm_confidence real CHECK (llm_confidence IS NULL OR llm_confidence BETWEEN 0 AND 1);
-- High severity stays 'candidate' (the schema requires reviewed_by before 'confirmed'); this marks
-- "classifier confirmed, waiting for a reviewer" for the admin review queue.
ALTER TABLE event ADD COLUMN IF NOT EXISTS review_requested_at timestamptz;
UPDATE event SET last_signal_at = detected_at WHERE last_signal_at IS NULL;

DO $$ BEGIN
  ALTER TABLE event ADD CONSTRAINT event_replay_window CHECK (replay_from IS NULL OR replay_to IS NULL OR replay_to >= replay_from);
EXCEPTION WHEN duplicate_object THEN NULL; END $$;

CREATE INDEX IF NOT EXISTS event_open_icao ON event (icao24, last_signal_at DESC)
  WHERE icao24 IS NOT NULL AND status IN ('candidate', 'confirmed', 'published');
CREATE INDEX IF NOT EXISTS event_open_callsign ON event (callsign, last_signal_at DESC)
  WHERE callsign IS NOT NULL AND status IN ('candidate', 'confirmed', 'published');
CREATE INDEX IF NOT EXISTS event_open_feed ON event (feed_id, last_signal_at DESC)
  WHERE status IN ('candidate', 'confirmed', 'published');
CREATE INDEX IF NOT EXISTS event_review_queue ON event (review_requested_at)
  WHERE status = 'candidate' AND review_requested_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS event_unclassified ON event (detected_at)
  WHERE status = 'candidate' AND classified_at IS NULL;
CREATE INDEX IF NOT EXISTS event_transmission_tx ON event_transmission (transmission_id);

-- The `events.confirmed` payload (OpenAPI Event). One definition for the worker and the API's
-- reviewer publish path so both write identical outbox rows.
CREATE OR REPLACE FUNCTION event_payload(e_id uuid) RETURNS jsonb LANGUAGE sql STABLE AS $$
  SELECT jsonb_strip_nulls(jsonb_build_object(
    'id', e.id,
    'type', e.type,
    'severity', e.severity,
    'status', e.status,
    'title', e.title,
    'summary', e.summary,
    'quote', e.quote,
    'airport_icao', e.airport_icao,
    'feed_id', e.feed_id,
    'icao24', e.icao24,
    'detected_at', to_char(e.detected_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
    'published_at', to_char(e.published_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
    'view_count', e.view_count,
    'replay_from', to_char(e.replay_from AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
    'replay_to', to_char(e.replay_to AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"')
  ))
  FROM event e WHERE e.id = e_id
$$;

-- Low/medium events publish without review up to this severity: "none" | "low" | "medium".
-- High severity and hijack always wait for a reviewer regardless.
INSERT INTO flag (key, value) VALUES ('events_autopublish_max_severity', '"medium"'::jsonb)
  ON CONFLICT (key) DO NOTHING;

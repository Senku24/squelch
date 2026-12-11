DROP INDEX IF EXISTS push_token_token;
DROP INDEX IF EXISTS attribution_icao24;
DROP INDEX IF EXISTS event_published_views;
DROP INDEX IF EXISTS event_high_severity_queue;
ALTER TABLE feed DROP COLUMN IF EXISTS legal_signoff_ref;
DROP TABLE IF EXISTS alert_preference;
DROP TABLE IF EXISTS admin_principal;

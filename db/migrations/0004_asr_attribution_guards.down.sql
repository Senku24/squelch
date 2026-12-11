DROP INDEX IF EXISTS transcript_rank;
DROP TRIGGER IF EXISTS attribution_never_blocked_trg ON attribution;
DROP FUNCTION IF EXISTS attribution_never_blocked();
ALTER TABLE attribution DROP CONSTRAINT IF EXISTS attribution_icao24_format;

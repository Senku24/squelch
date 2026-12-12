-- WP8: ASR attribution guards. Additive: strengthens constraints, never weakens them.

-- icao24 is 6 lowercase hex characters when present (NULL = unsure, no highlight).
ALTER TABLE attribution ADD CONSTRAINT attribution_icao24_format
  CHECK (icao24 IS NULL OR icao24 ~ '^[0-9a-f]{6}$') NOT VALID;
ALTER TABLE attribution VALIDATE CONSTRAINT attribution_icao24_format;

-- Defence in depth for the privacy rule: an attribution can never name a blocked aircraft
-- (by icao24, or by registration through the aircraft registry). The worker already filters;
-- the database turns any slip into "unsure" instead of storing a highlight.
CREATE FUNCTION attribution_never_blocked() RETURNS trigger AS $$
BEGIN
  IF NEW.icao24 IS NOT NULL AND (
       EXISTS (SELECT 1 FROM blocked_aircraft b WHERE b.icao24 = NEW.icao24)
       OR EXISTS (SELECT 1 FROM aircraft a JOIN blocked_aircraft b ON b.registration = a.registration
                  WHERE a.icao24 = NEW.icao24)) THEN
    NEW.icao24 := NULL;
    NEW.method := NEW.method || '+blocked';
  END IF;
  RETURN NEW;
END $$ LANGUAGE plpgsql;
CREATE TRIGGER attribution_never_blocked_trg BEFORE INSERT OR UPDATE OF icao24 ON attribution
  FOR EACH ROW EXECUTE FUNCTION attribution_never_blocked();

-- Labelling export and history read the best transcript per transmission by rank.
CREATE INDEX IF NOT EXISTS transcript_rank ON transcript (transmission_id, model_rank DESC, created_at DESC);

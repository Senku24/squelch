-- WP5 ingest: keep the receiver clock offset each transmission was corrected by, so backfill
-- coverage can be computed exactly in receiver time (contracts/edge-protocol.md "What the cloud
-- requests"; start_ts/end_ts are stored corrected: receiver time minus clock_offset_ms).
ALTER TABLE transmission ADD COLUMN IF NOT EXISTS clock_offset_ms integer NOT NULL DEFAULT 0;
-- Frames in the transmission (20 ms each); end_ts - start_ts = frames * 20 ms.
ALTER TABLE transmission ADD COLUMN IF NOT EXISTS frames integer NOT NULL DEFAULT 0 CHECK (frames >= 0);

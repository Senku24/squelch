-- WP6: refresh tokens, RevenueCat identity and trial end on entitlements.

ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS trial_ends_at timestamptz;
ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS updated_at timestamptz NOT NULL DEFAULT now();
-- Auto-renew state: false after a CANCELLATION, so the day-5 trial reminder is cancelled.
ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS will_renew boolean NOT NULL DEFAULT true;

-- RevenueCat app user id when it differs from app_user.id (purchases made before sign-in).
ALTER TABLE app_user ADD COLUMN IF NOT EXISTS revenuecat_app_user_id text UNIQUE;

-- Opaque refresh tokens, stored hashed. Rotated on every use; reusing a used token revokes the
-- whole family (theft detection).
CREATE TABLE IF NOT EXISTS refresh_token (
  token_hash  bytea PRIMARY KEY CHECK (octet_length(token_hash) = 32),
  user_id     uuid NOT NULL REFERENCES app_user(id) ON DELETE CASCADE,
  family      uuid NOT NULL,
  expires_at  timestamptz NOT NULL,
  used_at     timestamptz,
  revoked_at  timestamptz,
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS refresh_token_user ON refresh_token (user_id);
CREATE INDEX IF NOT EXISTS refresh_token_family ON refresh_token (family);

DROP TABLE IF EXISTS refresh_token;
ALTER TABLE app_user DROP COLUMN IF EXISTS revenuecat_app_user_id;
ALTER TABLE entitlement DROP COLUMN IF EXISTS updated_at;
ALTER TABLE entitlement DROP COLUMN IF EXISTS will_renew;
ALTER TABLE entitlement DROP COLUMN IF EXISTS trial_ends_at;

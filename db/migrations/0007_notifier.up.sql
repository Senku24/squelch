-- WP10 notifier: user push preferences, fan-out dedupe + daily cap, scheduled (trial reminder) pushes.
-- Additive only. The notifier reads alert_subscription (RLS enabled): run it as the table owner or a
-- role with BYPASSRLS; it never sets app.user_id.

-- Per-user push settings from PUT /v1/alerts (daily_cap, quiet_hours). The API writes
-- alert_preference (0006); the notifier reads this view and falls back to flag daily_push_cap (default 5) and to per-device quiet hours on push_token.
CREATE OR REPLACE VIEW notification_pref AS   -- (0007) read-only view of alert_preference (0006)
  SELECT user_id, daily_cap::integer AS daily_cap, quiet_start, quiet_end, tz, updated_at
  FROM alert_preference;

-- One fan-out decision per (event, user): replays of events.confirmed never re-count the cap or
-- re-queue a push. 'pending' rows are re-produced on replay (the sender's ledger dedupes).
CREATE TABLE IF NOT EXISTS push_fanout (
  event_id   uuid NOT NULL REFERENCES event(id),
  user_id    uuid NOT NULL REFERENCES app_user(id) ON DELETE CASCADE,
  local_day  date NOT NULL,                   -- the user's local day the push counted against
  outcome    text NOT NULL CHECK (outcome IN ('pending', 'queued', 'cap', 'quiet_hours')),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (event_id, user_id)
);
CREATE INDEX IF NOT EXISTS push_fanout_created ON push_fanout (created_at);
CREATE INDEX IF NOT EXISTS push_fanout_user ON push_fanout (user_id);

-- Atomic per-user daily cap: INSERT ... ON CONFLICT DO UPDATE ... WHERE sent < cap RETURNING.
CREATE TABLE IF NOT EXISTS push_daily_count (
  user_id uuid NOT NULL REFERENCES app_user(id) ON DELETE CASCADE,
  day     date NOT NULL,                      -- user's local day
  sent    integer NOT NULL DEFAULT 0 CHECK (sent >= 0),
  PRIMARY KEY (user_id, day)
);

-- Server-scheduled pushes (day-5 trial reminder, BUSINESS_LOGIC §6.5-6.6). One row per
-- (user, kind, ref); sent_at is the ledger (set before sending), cancelled_at when the user cancels.
CREATE TABLE IF NOT EXISTS scheduled_push (
  id            uuid PRIMARY KEY,
  user_id       uuid NOT NULL REFERENCES app_user(id) ON DELETE CASCADE,
  kind          text NOT NULL CHECK (kind IN ('trial_reminder')),
  ref           text NOT NULL,                -- trial_reminder: entitlement.id
  due_at        timestamptz NOT NULL,         -- trial_ends_at - 2 days (deferred past quiet hours)
  trial_ends_at timestamptz,
  product       text,
  enqueued_at   timestamptz,                  -- last produce to push.requests
  sent_at       timestamptz,
  cancelled_at  timestamptz,
  cancel_reason text,
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now(),
  UNIQUE (user_id, kind, ref),
  CHECK (sent_at IS NULL OR cancelled_at IS NULL),
  CHECK (cancelled_at IS NULL OR cancel_reason IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS scheduled_push_due ON scheduled_push (due_at)
  WHERE sent_at IS NULL AND cancelled_at IS NULL;

-- Matching lookups for fan-out (scope_kind, scope_value); the UNIQUE index leads with user_id.
CREATE INDEX IF NOT EXISTS alert_subscription_scope ON alert_subscription (scope_kind, scope_value);

-- WP10 notifier: user push preferences, fan-out dedupe + daily cap, scheduled (trial reminder) pushes.
-- Additive only. The notifier reads alert_subscription (RLS enabled): run it as the table owner or a
-- role with BYPASSRLS; it never sets app.user_id.

-- Per-user push settings from PUT /v1/alerts (daily_cap, quiet_hours). Written by the API; the
-- notifier falls back to flag daily_push_cap (default 5) and to per-device quiet hours on push_token.
CREATE TABLE IF NOT EXISTS notification_pref (
  user_id     uuid PRIMARY KEY REFERENCES app_user(id) ON DELETE CASCADE,
  daily_cap   integer CHECK (daily_cap BETWEEN 0 AND 20),
  quiet_start time,
  quiet_end   time,
  tz          text,                           -- IANA zone, e.g. America/Los_Angeles
  updated_at  timestamptz NOT NULL DEFAULT now(),
  CHECK ((quiet_start IS NULL) = (quiet_end IS NULL))
);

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

-- Alerts by email, and what's new for an agent that asks (#33). An account
-- can get its alerts by email next to, or instead of, Telegram: a bundle of
-- new deals at most every ten minutes. get_updates on /mcp tells an agent
-- what was found since it last asked.
--
-- The previous build still runs on this: it adds columns with defaults or
-- NULL, and one more kind of email.

-- +goose Up

-- alert_email: the account gets its alerts by email; since when, so turning
-- it on doesn't send what waited before; and when the last one went out.
-- updates_seen_at: when an agent last asked get_updates.
ALTER TABLE users
  ADD COLUMN alert_email boolean NOT NULL DEFAULT false,
  ADD COLUMN alert_email_since timestamptz,
  ADD COLUMN alert_email_sent_at timestamptz,
  ADD COLUMN updates_seen_at timestamptz;

-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'monitor_app') THEN
    GRANT UPDATE (alert_email, alert_email_since, alert_email_sent_at, updates_seen_at) ON users TO monitor_app;
  END IF;
END
$$;
-- +goose StatementEnd

-- When the alert went out by email, next to its Telegram state.
ALTER TABLE alerts ADD COLUMN emailed_at timestamptz;
CREATE INDEX alerts_to_email_idx ON alerts (watch_id, created_at) WHERE emailed_at IS NULL AND state <> 'cancelled';

ALTER TABLE emails DROP CONSTRAINT emails_kind_check;
ALTER TABLE emails ADD CONSTRAINT emails_kind_check CHECK (kind IN (
  'password_reset', 'password_changed', 'email_change', 'email_changed', 'account_deleted', 'account_restored',
  'signup_code', 'account_exists', 'contact', 'alert'));

-- +goose Down

DELETE FROM emails WHERE kind = 'alert';
ALTER TABLE emails DROP CONSTRAINT emails_kind_check;
ALTER TABLE emails ADD CONSTRAINT emails_kind_check CHECK (kind IN (
  'password_reset', 'password_changed', 'email_change', 'email_changed', 'account_deleted', 'account_restored',
  'signup_code', 'account_exists', 'contact'));
DROP INDEX alerts_to_email_idx;
ALTER TABLE alerts DROP COLUMN emailed_at;
ALTER TABLE users DROP COLUMN updates_seen_at, DROP COLUMN alert_email_sent_at, DROP COLUMN alert_email_since, DROP COLUMN alert_email;

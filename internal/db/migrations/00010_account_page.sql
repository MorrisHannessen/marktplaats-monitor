-- The account page (#17): change the email address with a link, undo that
-- from the old address, and delete an account softly, so signing in can
-- restore it.
--
-- The previous build still runs on this: it adds a nullable column, a table,
-- and more kinds of email.

-- +goose Up

-- When the account was deleted; NULL while it is active. A deleted account
-- can't sign in, and its sessions don't count, until signing in restores it.
ALTER TABLE users ADD COLUMN deleted_at timestamptz;

-- The app deletes and restores accounts, so it may write this column, next to
-- the ones #15 granted. It still can't change a role.
-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'monitor_app') THEN
    GRANT UPDATE (deleted_at) ON users TO monitor_app;
  END IF;
END
$$;
-- +goose StatementEnd

-- Links for changing the email address, stored as the SHA-256 of their token.
-- 'change' goes to the new address and holds it; 'undo' goes to the old
-- address once the change is confirmed, and holds that one. A newer change
-- link ends the older ones, which stay until they expire so they still count
-- for the hourly limit.
CREATE TABLE email_tokens (
  token_hash bytea PRIMARY KEY CHECK (length(token_hash) = 32),
  user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  purpose text NOT NULL CHECK (purpose IN ('change', 'undo')),
  email citext NOT NULL CHECK (length(email) BETWEEN 3 AND 254),
  created_at timestamptz NOT NULL,
  expires_at timestamptz NOT NULL,
  used_at timestamptz
);
CREATE INDEX email_tokens_user_id_idx ON email_tokens (user_id, purpose, created_at);
CREATE INDEX email_tokens_expires_at_idx ON email_tokens (expires_at);

ALTER TABLE emails DROP CONSTRAINT emails_kind_check;
ALTER TABLE emails ADD CONSTRAINT emails_kind_check CHECK (kind IN (
  'password_reset', 'password_changed', 'email_change', 'email_changed', 'account_deleted', 'account_restored'));

-- +goose Down

DELETE FROM emails WHERE kind NOT IN ('password_reset', 'password_changed');
ALTER TABLE emails DROP CONSTRAINT emails_kind_check;
ALTER TABLE emails ADD CONSTRAINT emails_kind_check CHECK (kind IN ('password_reset', 'password_changed'));
DROP TABLE email_tokens;
-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'monitor_app') THEN
    REVOKE UPDATE (deleted_at) ON users FROM monitor_app;
  END IF;
END
$$;
-- +goose StatementEnd
ALTER TABLE users DROP COLUMN deleted_at;

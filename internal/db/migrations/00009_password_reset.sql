-- Password reset by email (#16): one-time links, and an outbox the web app
-- sends from, so a request never waits for the email provider.
--
-- The previous build still runs on this: it only adds tables, and columns with
-- a default.

-- +goose Up

-- Only the hash of a link's token is kept, as with sessions. A new link ends
-- the account's older ones, so only the newest works. by_server marks a link
-- made with the reset-password command, the only kind that works for an admin.
CREATE TABLE password_resets (
  token_hash bytea PRIMARY KEY CHECK (length(token_hash) = 32),
  user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  created_at timestamptz NOT NULL,
  expires_at timestamptz NOT NULL,
  used_at timestamptz,
  by_server boolean NOT NULL DEFAULT false
);
CREATE INDEX password_resets_user_id_idx ON password_resets (user_id);
CREATE INDEX password_resets_expires_at_idx ON password_resets (expires_at);

-- Emails waiting to be sent, and the ones sent in the last 30 days. Requests
-- only add rows; one web copy sends them. Once a row is sent or given up, its
-- subject and bodies are emptied, so a reset link doesn't stay in the database.
-- Deleting an account deletes its emails.
CREATE TABLE emails (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  address citext NOT NULL CHECK (length(address) BETWEEN 3 AND 254),
  kind text NOT NULL CHECK (kind IN ('password_reset', 'password_changed')),
  subject text NOT NULL,
  text_body text NOT NULL,
  html_body text NOT NULL,
  created_at timestamptz NOT NULL,
  -- Not sent by then, it isn't sent at all: a reset email goes with its link.
  expires_at timestamptz NOT NULL,
  attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  next_attempt_at timestamptz NOT NULL,
  sent_at timestamptz,
  -- Given up: expired before the provider took it.
  failed_at timestamptz,
  last_error text NOT NULL DEFAULT ''
);
CREATE INDEX emails_due_idx ON emails (next_attempt_at) WHERE sent_at IS NULL AND failed_at IS NULL;
CREATE INDEX emails_user_id_idx ON emails (user_id, kind, created_at);
CREATE INDEX emails_created_at_idx ON emails (created_at);

-- Reset requests from one client IP in the hour from resets_since, like signups.
ALTER TABLE login_attempts
  ADD COLUMN resets integer NOT NULL DEFAULT 0 CHECK (resets >= 0),
  ADD COLUMN resets_since timestamptz;

-- +goose Down

ALTER TABLE login_attempts DROP COLUMN resets_since, DROP COLUMN resets;
DROP TABLE emails;
DROP TABLE password_resets;

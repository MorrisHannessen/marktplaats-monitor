-- Verify the email address at sign-up (#18): a sign-up waits here until its
-- owner types the code from the email or opens its link. Only then is the
-- users row made, so every account has a confirmed address.
--
-- The previous build still runs on this: it adds a table, a nullable column
-- and more kinds of email, and every email it queues still has a user_id.

-- +goose Up

-- One pending sign-up per address; signing up again replaces it. existing
-- marks an address that already has an account: that row looks the same from
-- outside, but its code and link were never sent, so it can't be confirmed.
-- Only hashes are kept: of the mp_signup cookie (ticket), of the code (with
-- the row's id) and of the link's token.
CREATE TABLE pending_signups (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  email citext NOT NULL UNIQUE CHECK (length(email) BETWEEN 3 AND 254),
  existing boolean NOT NULL,
  ticket_hash bytea NOT NULL UNIQUE CHECK (length(ticket_hash) = 32),
  salt bytea NOT NULL,
  password_hash bytea NOT NULL,
  code_hash bytea NOT NULL CHECK (length(code_hash) = 32),
  link_hash bytea NOT NULL UNIQUE CHECK (length(link_hash) = 32),
  language text NOT NULL CHECK (language IN ('nl', 'en')),
  -- The product from the landing page and the answer to "Wil je MCP
  -- gebruiken?", so a link opened in another browser carries on the same way.
  prompt text NOT NULL DEFAULT '' CHECK (length(prompt) <= 300),
  mcp boolean NOT NULL DEFAULT false,
  wrong_tries integer NOT NULL DEFAULT 0 CHECK (wrong_tries >= 0),
  -- For the resend limits: codes sent since first_sent_at, at most a few an
  -- hour, and at least a minute after last_sent_at.
  codes_sent integer NOT NULL DEFAULT 1 CHECK (codes_sent >= 1),
  first_sent_at timestamptz NOT NULL,
  last_sent_at timestamptz NOT NULL,
  created_at timestamptz NOT NULL,
  -- The code and the link work until then: an hour after the last send.
  expires_at timestamptz NOT NULL,
  done_at timestamptz
);
CREATE INDEX pending_signups_expires_at_idx ON pending_signups (expires_at);

-- An email with the code goes to an address without an account yet: it
-- belongs to the pending sign-up instead, and goes with it.
ALTER TABLE emails ALTER COLUMN user_id DROP NOT NULL;
ALTER TABLE emails ADD COLUMN signup_id uuid REFERENCES pending_signups ON DELETE CASCADE;
ALTER TABLE emails ADD CONSTRAINT emails_owner_check CHECK ((user_id IS NULL) <> (signup_id IS NULL));
CREATE INDEX emails_signup_id_idx ON emails (signup_id) WHERE signup_id IS NOT NULL;

ALTER TABLE emails DROP CONSTRAINT emails_kind_check;
ALTER TABLE emails ADD CONSTRAINT emails_kind_check CHECK (kind IN (
  'password_reset', 'password_changed', 'email_change', 'email_changed', 'account_deleted', 'account_restored',
  'signup_code', 'account_exists'));

-- +goose Down

DELETE FROM emails WHERE kind IN ('signup_code', 'account_exists') OR user_id IS NULL;
ALTER TABLE emails DROP CONSTRAINT emails_kind_check;
ALTER TABLE emails ADD CONSTRAINT emails_kind_check CHECK (kind IN (
  'password_reset', 'password_changed', 'email_change', 'email_changed', 'account_deleted', 'account_restored'));
ALTER TABLE emails DROP CONSTRAINT emails_owner_check;
ALTER TABLE emails DROP COLUMN signup_id;
ALTER TABLE emails ALTER COLUMN user_id SET NOT NULL;
DROP TABLE pending_signups;

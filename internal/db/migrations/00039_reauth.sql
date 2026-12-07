-- Proving it's you again (#107): making an AI key, letting an app in and the
-- first password need a sign-in, a password or an emailed code from the last
-- 10 minutes, so a stolen session can't set up a way back in.
--
-- Additive: the previous build doesn't read these. Its sessions get no
-- reauth_at, so they ask again; its emails table accepts the new kind only
-- after this, and the Down removes those emails first.

-- +goose Up

-- When this session last proved it's the account's owner: a sign-in, or a
-- password or code typed for it.
ALTER TABLE sessions ADD COLUMN reauth_at timestamptz;

-- A code emailed to prove it's the owner, one per session at a time, with
-- its own limits: another session (a stolen one) can't use up, replace or
-- guess away this one's, nor touch the code sign-in's. Ending the session
-- ends its code.
CREATE TABLE reauth_codes (
  token_hash bytea PRIMARY KEY REFERENCES sessions ON DELETE CASCADE,
  code_hash bytea NOT NULL CHECK (length(code_hash) = 32),
  salt bytea NOT NULL CHECK (length(salt) = 32),
  wrong integer NOT NULL DEFAULT 0,
  -- Codes sent since first_sent_at, for the limit per hour.
  sent integer NOT NULL DEFAULT 1,
  first_sent_at timestamptz NOT NULL,
  last_sent_at timestamptz NOT NULL,
  expires_at timestamptz NOT NULL
);

ALTER TABLE emails DROP CONSTRAINT emails_kind_check;
ALTER TABLE emails ADD CONSTRAINT emails_kind_check CHECK (kind IN (
  'password_reset', 'password_changed', 'email_change', 'email_changed', 'account_deleted', 'account_restored',
  'signup_code', 'account_exists', 'contact', 'alert', 'reauth_code'));

-- +goose Down

DELETE FROM emails WHERE kind = 'reauth_code';
ALTER TABLE emails DROP CONSTRAINT emails_kind_check;
ALTER TABLE emails ADD CONSTRAINT emails_kind_check CHECK (kind IN (
  'password_reset', 'password_changed', 'email_change', 'email_changed', 'account_deleted', 'account_restored',
  'signup_code', 'account_exists', 'contact', 'alert'));
DROP TABLE reauth_codes;
ALTER TABLE sessions DROP COLUMN reauth_at;

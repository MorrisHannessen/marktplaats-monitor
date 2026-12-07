-- Signing in or up with a code from the email, without a password (#33):
-- for AI agents (/agent/sign-up) and on the sign-in page that Claude and
-- ChatGPT open. A new address gets an account with no password yet; an
-- address with an account gets a sign-in code.
--
-- The previous build still runs on this: it adds columns with defaults, and
-- the rows of a code sign-in look like sign-ups whose code it never sent.

-- +goose Up

-- false for an account made with a code: it has a random password nobody
-- knows until its owner chooses one ("Wachtwoord instellen" on Profiel).
ALTER TABLE users ADD COLUMN password_set boolean NOT NULL DEFAULT true;

-- The app makes those accounts and sets the column when a password is chosen.
-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'monitor_app') THEN
    GRANT INSERT (password_set), UPDATE (password_set) ON users TO monitor_app;
  END IF;
END
$$;
-- +goose StatementEnd

-- A code sign-in: its code is checked with the address, not a browser's
-- ticket, and an address with an account gets a real code too. agent is the
-- name of the AI agent that asked, which the email shows.
ALTER TABLE pending_signups ADD COLUMN by_code boolean NOT NULL DEFAULT false;
ALTER TABLE pending_signups ADD COLUMN agent text NOT NULL DEFAULT '' CHECK (length(agent) <= 40);

-- Counters that outlive a code: per address, the codes sent and the wrong
-- codes in the last day; for everyone, the wrong codes in the last hour. A
-- code row is replaced by every new code, so it can't keep them itself.
-- key is 'sent:<address>', 'wrong:<address>' or 'wrong:*'.
CREATE TABLE code_limits (
  key text PRIMARY KEY CHECK (length(key) <= 270),
  count integer NOT NULL CHECK (count >= 0),
  since timestamptz NOT NULL
);

-- +goose Down

DROP TABLE code_limits;

ALTER TABLE pending_signups DROP COLUMN agent;
ALTER TABLE pending_signups DROP COLUMN by_code;
ALTER TABLE users DROP COLUMN password_set;

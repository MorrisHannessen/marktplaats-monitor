-- Acting on Marktplaats as the user (#75): the state of each account's
-- signed-in session, and the chat of each negotiation. State only: the
-- session itself (cookies, sealed) is #74's, in a migration of its own. See
-- docs/BUYER.md.
--
-- An account without a row has no session yet: the sender finds none and
-- writes needs_login. The previous build still runs on this: it only adds a
-- table and a column nothing old reads.

-- +goose Up

CREATE TABLE marktplaats_sessions (
  user_id uuid PRIMARY KEY REFERENCES users ON DELETE CASCADE,
  status text NOT NULL DEFAULT 'needs_login'
    CHECK (status IN ('ok', 'needs_login', 'blocked', 'challenged', 'rate_limited')),
  -- The account's own Marktplaats user ID, which marks its messages and bids.
  -- #74 fills it when it connects; empty while unknown.
  mp_user_id text NOT NULL DEFAULT '' CHECK (length(mp_user_id) <= 100),
  -- A short reason for the status, never a seller's words or a secret.
  detail text NOT NULL DEFAULT '' CHECK (length(detail) <= 200),
  status_at timestamptz NOT NULL DEFAULT now(),
  -- When the user was told of this status; NULL while not yet.
  notified_at timestamptz,
  updated_at timestamptz NOT NULL DEFAULT now(),
  -- Every write is UPDATE ... WHERE version = the one read, and adds one, so
  -- a late write (a stop seen before #74 connected again) can't undo a newer
  -- one. 0 is no row.
  version bigint NOT NULL DEFAULT 1 CHECK (version > 0)
);

-- The negotiation's chat on Marktplaats, once found.
ALTER TABLE negotiations ADD COLUMN conversation_id text
  CHECK (conversation_id IS NULL OR conversation_id <> '' AND length(conversation_id) <= 200);

-- An action handed back after an error tries again no sooner than retry_at,
-- and gives up after a few releases, so a failing read doesn't hammer
-- Marktplaats.
ALTER TABLE buyer_actions ADD COLUMN retry_at timestamptz,
  ADD COLUMN releases integer NOT NULL DEFAULT 0 CHECK (releases >= 0);
-- The claim's pace: an account's last finished action and its day's count.
CREATE INDEX buyer_actions_finished_idx ON buyer_actions (user_id, finished_at) WHERE status IN ('sent', 'failed');

-- +goose Down

DROP INDEX buyer_actions_finished_idx;
ALTER TABLE buyer_actions DROP COLUMN releases, DROP COLUMN retry_at;
ALTER TABLE negotiations DROP COLUMN conversation_id;
DROP TABLE marktplaats_sessions;

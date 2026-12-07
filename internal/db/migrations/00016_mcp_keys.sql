-- Keys for AI agents (#33): an account makes a key on Profiel or /koppelen,
-- and an agent such as Claude Code or Codex sends it with every call to /mcp
-- as "Authorization: Bearer mm_…". Like a session, only its SHA-256 is
-- stored. The OAuth sign-in of #33 comes later and gets tables of its own.
--
-- The previous build still runs on this: it only adds two tables.

-- +goose Up

CREATE TABLE mcp_keys (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  token_hash bytea NOT NULL UNIQUE CHECK (length(token_hash) = 32),
  -- The key's last four characters, so the page can tell keys apart.
  hint text NOT NULL CHECK (length(hint) = 4),
  created_at timestamptz NOT NULL,
  last_used_at timestamptz
);
CREATE INDEX mcp_keys_user_id_idx ON mcp_keys (user_id);

-- Tool calls per account in the minute from since, so an agent stuck in a
-- loop can't flood the server.
CREATE TABLE mcp_calls (
  user_id uuid PRIMARY KEY REFERENCES users ON DELETE CASCADE,
  calls integer NOT NULL CHECK (calls >= 0),
  since timestamptz NOT NULL
);

-- +goose Down

DROP TABLE mcp_calls;
DROP TABLE mcp_keys;

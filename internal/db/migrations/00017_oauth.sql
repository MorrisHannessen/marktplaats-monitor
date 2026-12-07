-- OAuth for MCP (#33): Claude on claude.ai and ChatGPT sign in to /mcp with
-- the account a user already has. The app is its own authorization server.
-- Tokens and codes are stored as their SHA-256, like sessions and keys.
--
-- oauth_states (00003) is the Marktplaats account connection and stays as it is.
--
-- The previous build still runs on this: it only adds tables.

-- +goose Up

-- An app that asks for access. Registered ones come from /oauth/register
-- (RFC 7591); metadata ones have an https URL as client_id, and their
-- document was read from it (Client ID Metadata Documents).
CREATE TABLE oauth_clients (
  client_id text PRIMARY KEY CHECK (length(client_id) BETWEEN 1 AND 512),
  kind text NOT NULL CHECK (kind IN ('registered', 'metadata')),
  name text NOT NULL CHECK (length(name) <= 200),
  redirect_uris text[] NOT NULL CHECK (cardinality(redirect_uris) BETWEEN 1 AND 10),
  -- Only for a registered client that asked for a secret.
  secret_hash bytea CHECK (secret_hash IS NULL OR length(secret_hash) = 32),
  -- Who registered it, as limitKey counts clients, for 10 an hour per IP.
  registered_by text,
  created_at timestamptz NOT NULL,
  -- When a metadata document was read; it is read again after a day.
  fetched_at timestamptz,
  last_used_at timestamptz
);
CREATE INDEX oauth_clients_registered_idx ON oauth_clients (registered_by, created_at) WHERE kind = 'registered';

-- One Toestaan: an account let a client in. Ontkoppelen deletes it, and its
-- codes and tokens with it.
CREATE TABLE oauth_grants (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  client_id text NOT NULL REFERENCES oauth_clients ON DELETE CASCADE,
  -- The host the client sends the user back to, which the page shows.
  redirect_host text NOT NULL,
  scope text NOT NULL,
  -- The /mcp URL the tokens are for (RFC 8707).
  resource text NOT NULL,
  created_at timestamptz NOT NULL,
  last_used_at timestamptz
);
CREATE INDEX oauth_grants_user_id_idx ON oauth_grants (user_id);
CREATE INDEX oauth_grants_client_id_idx ON oauth_grants (client_id);

-- A code works once, for a minute, with PKCE S256.
CREATE TABLE oauth_codes (
  code_hash bytea PRIMARY KEY CHECK (length(code_hash) = 32),
  grant_id uuid NOT NULL REFERENCES oauth_grants ON DELETE CASCADE,
  redirect_uri text NOT NULL,
  code_challenge text NOT NULL,
  expires_at timestamptz NOT NULL,
  used_at timestamptz
);
CREATE INDEX oauth_codes_grant_id_idx ON oauth_codes (grant_id);

-- An access token works for an hour. A refresh token works until it went
-- unused for 30 days, and is replaced on every use: one used again revokes
-- the whole grant.
CREATE TABLE oauth_tokens (
  token_hash bytea PRIMARY KEY CHECK (length(token_hash) = 32),
  grant_id uuid NOT NULL REFERENCES oauth_grants ON DELETE CASCADE,
  kind text NOT NULL CHECK (kind IN ('access', 'refresh')),
  expires_at timestamptz NOT NULL,
  used_at timestamptz
);
CREATE INDEX oauth_tokens_grant_id_idx ON oauth_tokens (grant_id);
CREATE INDEX oauth_tokens_expires_at_idx ON oauth_tokens (expires_at);

-- +goose Down

DROP TABLE oauth_tokens;
DROP TABLE oauth_codes;
DROP TABLE oauth_grants;
DROP TABLE oauth_clients;

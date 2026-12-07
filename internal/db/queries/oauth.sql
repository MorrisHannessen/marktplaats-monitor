-- OAuth for MCP (#33): the clients, the grants an account gave them, and
-- their codes and tokens. See 00017_oauth.sql.

-- name: GetOAuthClient :one
SELECT client_id, kind, name, redirect_uris, secret_hash, fetched_at
FROM oauth_clients WHERE client_id = @client_id;

-- name: SaveMetadataClient :exec
-- A client whose client_id is the URL of its metadata document, as just read.
INSERT INTO oauth_clients (client_id, kind, name, redirect_uris, created_at, fetched_at)
VALUES (@client_id, 'metadata', @name, @redirect_uris, @now, @now)
ON CONFLICT (client_id) DO UPDATE SET name = excluded.name, redirect_uris = excluded.redirect_uris, fetched_at = excluded.fetched_at
WHERE oauth_clients.kind = 'metadata';

-- name: CountOAuthRegistrations :one
-- Clients one IP registered since window_start.
SELECT count(*) FROM oauth_clients
WHERE kind = 'registered' AND registered_by = @registered_by AND created_at > @window_start;

-- name: LockOAuthRegistrations :exec
-- Holds the count of one address's registrations until the transaction ends,
-- so requests at the same moment can't all see room under the limit (#110).
SELECT pg_advisory_xact_lock(hashtext('oauth_register:' || @registered_by::text));

-- name: LockAllOAuthRegistrations :exec
-- The same for the total of unused clients, taken after the address's lock
-- and only by a request within its address's limit (#110).
SELECT pg_advisory_xact_lock(hashtext('oauth_register'));

-- name: CountUnusedOAuthClients :one
-- Registered clients created since since that nobody has used yet: what the
-- total cap counts (#110). Older ones are the cleanup's.
SELECT count(*) FROM oauth_clients
WHERE kind = 'registered' AND last_used_at IS NULL AND created_at > @since;

-- name: CreateRegisteredClient :exec
INSERT INTO oauth_clients (client_id, kind, name, redirect_uris, secret_hash, registered_by, created_at)
VALUES (@client_id, 'registered', @name, @redirect_uris, @secret_hash, @registered_by, @now);

-- name: DeleteUnusedOAuthClients :execrows
-- At most max clients stored before before that never got a Toestaan. A
-- client that did keeps its client_id for good: ChatGPT and others store it
-- and come back with it, and an unknown one leaves the user stuck on the
-- consent page. oauth_clients_unused_idx finds them (#110).
DELETE FROM oauth_clients WHERE client_id IN (
  SELECT c.client_id FROM oauth_clients c
  WHERE c.kind = 'registered' AND c.last_used_at IS NULL AND c.created_at < @before
    AND NOT EXISTS (SELECT 1 FROM oauth_grants g WHERE g.client_id = c.client_id)
  ORDER BY c.created_at
  LIMIT sqlc.arg(max)::int
)
-- Checked again on the row itself: a Toestaan that touched the client while
-- this waited for its lock keeps it.
AND last_used_at IS NULL;

-- name: CreateOAuthGrant :one
INSERT INTO oauth_grants (user_id, client_id, redirect_host, scope, resource, created_at)
VALUES (@user_id, @client_id, @redirect_host, @scope, @resource, @now)
RETURNING id;

-- name: CreateOAuthCode :exec
INSERT INTO oauth_codes (code_hash, grant_id, redirect_uri, code_challenge, expires_at)
VALUES (@code_hash, @grant_id, @redirect_uri, @code_challenge, @expires_at);

-- name: GetOAuthCode :one
-- A code, with the grant it is for. The account must still be able to sign in.
SELECT c.grant_id, c.redirect_uri, c.code_challenge, c.expires_at, c.used_at, g.client_id, g.scope, g.resource
FROM oauth_codes c
JOIN oauth_grants g ON g.id = c.grant_id
JOIN users u ON u.id = g.user_id
WHERE c.code_hash = @code_hash AND u.deleted_at IS NULL AND u.blocked_at IS NULL;

-- name: UseOAuthCode :execrows
-- Marks a code used. 0 rows: it was used already, maybe at this moment.
UPDATE oauth_codes SET used_at = @now WHERE code_hash = @code_hash AND used_at IS NULL;

-- name: CreateOAuthToken :exec
INSERT INTO oauth_tokens (token_hash, grant_id, kind, expires_at)
VALUES (@token_hash, @grant_id, @kind, @expires_at);

-- name: GetOAuthRefreshToken :one
SELECT t.grant_id, t.expires_at, t.used_at, g.client_id, g.scope, g.resource
FROM oauth_tokens t
JOIN oauth_grants g ON g.id = t.grant_id
JOIN users u ON u.id = g.user_id
WHERE t.token_hash = @token_hash AND t.kind = 'refresh' AND u.deleted_at IS NULL AND u.blocked_at IS NULL;

-- name: UseOAuthToken :execrows
-- Marks a refresh token used. 0 rows: it was used already, maybe at this moment.
UPDATE oauth_tokens SET used_at = @now WHERE token_hash = @token_hash AND used_at IS NULL;

-- name: LockOAuthGrant :execrows
-- Holds the grant until the token transaction ends, so two refreshes of one
-- grant take turns and the second sees the first one's new token (#108). 0
-- rows: the grant ended meanwhile.
SELECT 1 FROM oauth_grants WHERE id = @id FOR UPDATE;

-- name: RetireOAuthRefreshTokens :exec
-- Before a refresh stores its new refresh token, the grant's other unused
-- ones stop working, as used long ago: a grant has one chain. Two uses of
-- one refresh token in its grace minute (a client's retry, or a thief) leave
-- only the newest pair, and the other's next use ends the grant (#108).
UPDATE oauth_tokens SET used_at = 'epoch'
WHERE grant_id = @grant_id AND kind = 'refresh' AND used_at IS NULL;

-- name: OAuthTokenGrant :one
-- The grant and client of any token, for /oauth/revoke.
SELECT t.grant_id, g.client_id FROM oauth_tokens t JOIN oauth_grants g ON g.id = t.grant_id
WHERE t.token_hash = @token_hash;

-- name: OAuthAccessAccount :one
-- The account behind an access token that still works. A deleted or blocked
-- account's tokens find nothing, like its sessions and keys.
SELECT t.grant_id, g.last_used_at, g.resource, u.id, u.email, u.language
FROM oauth_tokens t
JOIN oauth_grants g ON g.id = t.grant_id
JOIN users u ON u.id = g.user_id
WHERE t.token_hash = @token_hash AND t.kind = 'access' AND t.expires_at > @now
  AND u.deleted_at IS NULL AND u.blocked_at IS NULL;

-- name: TouchOAuthGrant :exec
-- A grant and its client were used now.
WITH g AS (UPDATE oauth_grants SET last_used_at = @now WHERE id = @id RETURNING client_id)
UPDATE oauth_clients SET last_used_at = @now WHERE client_id IN (SELECT client_id FROM g);

-- name: DeleteOAuthGrant :one
DELETE FROM oauth_grants WHERE id = @id RETURNING user_id;

-- name: AgentGrantWorks :one
-- Whether the app's grant still works for the account (#158), like
-- AgentKeyWorks.
SELECT EXISTS (
  SELECT 1 FROM oauth_grants g JOIN users u ON u.id = g.user_id
  WHERE g.id = @grant_id AND g.user_id = @user_id AND u.deleted_at IS NULL AND u.blocked_at IS NULL
);

-- name: DeleteUserOAuthGrant :execrows
-- Ontkoppelen on Profiel.
DELETE FROM oauth_grants WHERE id = @id AND user_id = @user_id;

-- name: ListUserOAuthGrants :many
-- The apps an account let in, newest first. A grant whose code was never
-- used has no tokens and isn't listed.
SELECT g.id, c.name, g.redirect_host, g.created_at, g.last_used_at
FROM oauth_grants g JOIN oauth_clients c ON c.client_id = g.client_id
WHERE g.user_id = @user_id AND EXISTS (SELECT 1 FROM oauth_tokens t WHERE t.grant_id = g.id)
ORDER BY g.created_at DESC, g.id DESC;

-- name: DeleteOldOAuth :exec
-- Codes and tokens that ran out, and grants that have nothing left that works
-- and are older than grant_before.
WITH t AS (DELETE FROM oauth_tokens WHERE expires_at < @now),
     c AS (DELETE FROM oauth_codes WHERE expires_at < @now)
DELETE FROM oauth_grants g
WHERE g.created_at < @grant_before
  AND NOT EXISTS (SELECT 1 FROM oauth_tokens t2 WHERE t2.grant_id = g.id AND t2.expires_at >= @now);

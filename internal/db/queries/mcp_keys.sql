-- Keys for AI agents (#33), and how many tool calls each account made.

-- name: CreateMCPKey :one
INSERT INTO mcp_keys (user_id, token_hash, hint, created_at)
VALUES (@user_id, @token_hash, @hint, @created_at)
RETURNING id, hint, created_at, last_used_at;

-- name: CountMCPKeys :one
SELECT count(*) FROM mcp_keys WHERE user_id = @user_id;

-- name: ListMCPKeys :many
-- Newest first.
SELECT id, hint, created_at, last_used_at FROM mcp_keys
WHERE user_id = @user_id
ORDER BY created_at DESC, id DESC;

-- name: DeleteMCPKey :execrows
DELETE FROM mcp_keys WHERE id = @id AND user_id = @user_id;

-- name: DeleteUserAgentAccess :exec
-- Every key of the account stops working, and so does every app it let in
-- with OAuth (#107: store/reauth.go endAgentsAndChat).
WITH g AS (DELETE FROM oauth_grants og WHERE og.user_id = @user_id)
DELETE FROM mcp_keys k WHERE k.user_id = @user_id;

-- name: AgentKeyWorks :one
-- Whether the key still works for the account (#158): it wasn't revoked or
-- ended by a clean-up, and the account isn't deleted or blocked.
SELECT EXISTS (
  SELECT 1 FROM mcp_keys k JOIN users u ON u.id = k.user_id
  WHERE k.id = @key_id AND k.user_id = @user_id AND u.deleted_at IS NULL AND u.blocked_at IS NULL
);

-- name: MCPKeyAccount :one
-- The key's account. A deleted or blocked account's keys find nothing, like
-- its sessions.
SELECT k.id AS key_id, k.last_used_at, u.id, u.email, u.language
FROM mcp_keys k JOIN users u ON u.id = k.user_id
WHERE k.token_hash = @token_hash AND u.deleted_at IS NULL AND u.blocked_at IS NULL;

-- name: TouchMCPKey :exec
UPDATE mcp_keys SET last_used_at = @now WHERE id = @id;

-- name: CountMCPCall :one
-- Counts one tool call of the account and returns the calls in its current
-- minute, this one included. A new minute starts the count again.
INSERT INTO mcp_calls AS c (user_id, calls, since) VALUES (@user_id, 1, @now)
ON CONFLICT (user_id) DO UPDATE SET
  calls = CASE WHEN c.since <= @window_start THEN 1 ELSE c.calls + 1 END,
  since = CASE WHEN c.since <= @window_start THEN @now ELSE c.since END
RETURNING calls;

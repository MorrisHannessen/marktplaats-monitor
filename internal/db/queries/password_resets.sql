-- Password reset (#16): one-time links, stored as the SHA-256 of their token.

-- name: CountResetRequest :one
-- Counts a reset request from an IP and returns how many it made in the hour
-- since the first of them; an hour later the count starts again.
INSERT INTO login_attempts AS a (ip, resets, resets_since, updated_at) VALUES (@ip, 1, @now, @now)
ON CONFLICT (ip) DO UPDATE SET
  resets = CASE WHEN a.resets_since IS NULL OR a.resets_since <= @window_start THEN 1 ELSE a.resets + 1 END,
  resets_since = CASE WHEN a.resets_since IS NULL OR a.resets_since <= @window_start THEN excluded.resets_since ELSE a.resets_since END,
  updated_at = excluded.updated_at
RETURNING resets;

-- name: LockUserByEmail :one
-- The account with this email, held until the transaction ends, so two
-- requests for the same account take turns. Every transaction that changes an
-- account's links locks its users row first, then its links: one order, so they
-- can't deadlock.
SELECT id, email, role, language, blocked_at FROM users WHERE email = @email FOR UPDATE;

-- name: LockUser :one
SELECT id, email, role, language, blocked_at FROM users WHERE id = @id FOR UPDATE;

-- name: CountResetEmails :one
-- How many reset emails an account got since @since: the form sends at most a
-- few an hour to one address.
SELECT count(*) FROM emails WHERE user_id = @user_id AND kind = 'password_reset' AND created_at > @since;

-- name: DeleteUserPasswordResets :exec
-- A new link ends the account's older ones, so only the newest works. make-admin
-- ends them too: a link asked for with the form must not work for an admin.
DELETE FROM password_resets WHERE user_id = @user_id;

-- name: CreatePasswordReset :exec
INSERT INTO password_resets (token_hash, user_id, created_at, expires_at, by_server)
VALUES (@token_hash, @user_id, @created_at, @expires_at, @by_server);

-- name: PasswordReset :one
-- A link that still works, with its account as it is now. The caller refuses
-- a link from the form for an admin or a blocked account.
SELECT r.user_id, r.by_server, u.email, u.role, u.language, u.blocked_at
FROM password_resets r JOIN users u ON u.id = r.user_id
WHERE r.token_hash = @token_hash AND r.used_at IS NULL AND r.expires_at > @now;

-- name: ClaimPasswordReset :one
-- The same, holding the link's row until the transaction ends, so a link is
-- used once even when it's sent twice at the same moment.
SELECT r.user_id, r.by_server, u.email, u.role, u.language, u.blocked_at
FROM password_resets r JOIN users u ON u.id = r.user_id
WHERE r.token_hash = @token_hash AND r.used_at IS NULL AND r.expires_at > @now
FOR UPDATE OF r;

-- name: UsePasswordReset :exec
UPDATE password_resets SET used_at = @now WHERE token_hash = @token_hash;

-- name: DeleteOtherPasswordResets :exec
DELETE FROM password_resets WHERE user_id = @user_id AND token_hash <> @token_hash;

-- name: DeleteOldPasswordResets :exec
-- Used and expired links go a day later.
DELETE FROM password_resets WHERE expires_at < @before OR used_at < @before;

-- name: SetUserPassword :execrows
-- A password chosen by its owner: an account made with a code has one now.
UPDATE users SET salt = @salt, password_hash = @password_hash, password_set = true WHERE id = @id;

-- name: CancelResetEmails :exec
-- A link that is replaced or used takes its email along when that is still
-- waiting in the outbox, so no dead link goes out and no token stays behind.
UPDATE emails SET failed_at = @now, subject = '', text_body = '', html_body = '', last_error = 'replaced'
WHERE user_id = @user_id AND kind = 'password_reset' AND sent_at IS NULL AND failed_at IS NULL;

-- name: DeleteUserSessions :exec
-- Signs the account out everywhere.
DELETE FROM sessions WHERE user_id = @user_id;

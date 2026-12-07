-- The admin page for accounts: the list, and blocking and unblocking.

-- name: AdminAccounts :many
-- Every account, newest first, or only @id: what the admin page shows of it.
-- products counts the watches that aren't archived, active_products those of
-- them that are switched on, sessions the sessions that still work, and
-- pending_email is the address waiting for its link, empty for none.
SELECT u.id, u.email, u.role, u.language, u.created_at, u.last_sign_in_at, u.blocked_at, u.deleted_at,
  (SELECT count(*) FROM watches w WHERE w.user_id = u.id AND w.archived_at IS NULL) AS products,
  (SELECT count(*) FROM watches w WHERE w.user_id = u.id AND w.archived_at IS NULL AND w.enabled) AS active_products,
  (SELECT count(*) FROM sessions s WHERE s.user_id = u.id AND s.expires_at > @now::timestamptz) AS sessions,
  coalesce((
    SELECT t.email FROM email_tokens t
    WHERE t.user_id = u.id AND t.purpose = 'change' AND t.used_at IS NULL AND t.expires_at > @now::timestamptz
    ORDER BY t.created_at DESC
    LIMIT 1
  ), '')::text AS pending_email
FROM users u
WHERE sqlc.narg(id)::uuid IS NULL OR u.id = sqlc.narg(id)::uuid
ORDER BY u.created_at DESC, u.id DESC;

-- name: AdminPendingSignups :many
-- The sign-ups waiting for their code or link, newest first. A row for an
-- address that has an account is left out: it can never be confirmed.
SELECT email, created_at, expires_at FROM pending_signups
WHERE NOT existing AND done_at IS NULL AND expires_at > @now
ORDER BY created_at DESC, id DESC;

-- name: BlockUser :exec
-- A second block keeps the time of the first.
UPDATE users SET blocked_at = @now WHERE id = @id AND blocked_at IS NULL;

-- name: UnblockUser :exec
UPDATE users SET blocked_at = NULL WHERE id = @id;

-- name: HoldUserWatches :exec
-- A block leaves the watches' settings as they are, but a check that runs
-- now throws its results away (the new revision), and a requested one is
-- cancelled.
UPDATE watches SET check_requested_at = NULL, revision = revision + 1
WHERE user_id = @user_id AND archived_at IS NULL;

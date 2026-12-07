-- Each account's Marktplaats session: its state (#75) and the session
-- itself, sealed (#74).

-- name: MarktplaatsSession :one
SELECT * FROM marktplaats_sessions WHERE user_id = @user_id;

-- name: InsertMarktplaatsSession :execrows
-- The first status of an account without a row; nothing when one came.
INSERT INTO marktplaats_sessions (user_id, status, detail, status_at, updated_at)
VALUES (@user_id, @status, @detail, sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz)
ON CONFLICT (user_id) DO NOTHING;

-- name: UpdateMarktplaatsSessionStatus :many
-- Sets the status when the row is still at version; a new status starts
-- unnotified, with status_at now. needs_login and blocked drop the session
-- (#74). No row: another write came first.
UPDATE marktplaats_sessions
SET status = @status, detail = @detail, updated_at = sqlc.arg(now)::timestamptz, version = version + 1,
    status_at = CASE WHEN status = @status THEN status_at ELSE sqlc.arg(now)::timestamptz END,
    notified_at = CASE WHEN status = @status THEN notified_at ELSE NULL END,
    sealed = CASE WHEN @status IN ('needs_login', 'blocked') THEN NULL ELSE sealed END
WHERE user_id = @user_id AND version = @version
RETURNING notified_at, version;

-- name: MarkMarktplaatsSessionNotified :exec
-- Only the version the notice was about: a newer stop is told on its own.
UPDATE marktplaats_sessions SET notified_at = sqlc.arg(now)::timestamptz WHERE user_id = @user_id AND version = @version AND notified_at IS NULL;

-- name: LiftRateLimits :execrows
-- A rate limit lifts on its own after a pause: the session is ok again.
UPDATE marktplaats_sessions
SET status = 'ok', detail = '', version = version + 1, status_at = sqlc.arg(now)::timestamptz, notified_at = NULL, updated_at = sqlc.arg(now)::timestamptz
WHERE status = 'rate_limited' AND status_at <= sqlc.arg(since)::timestamptz;

-- name: BuyerChatsToRead :many
-- The open negotiations the inbox reader looks at: not dry runs, of accounts
-- whose session is ok, an admin's (until #83) that isn't blocked or deleted,
-- with what they sent.
SELECT n.id, n.user_id, n.item_id, n.conversation_id, n.created_at, m.mp_user_id, m.version,
  EXISTS (SELECT FROM buyer_actions a WHERE a.negotiation_id = n.id AND a.kind = 'bid' AND a.status = 'sent')::boolean AS has_bid
FROM negotiations n JOIN marktplaats_sessions m ON m.user_id = n.user_id AND m.status = 'ok'
JOIN users u ON u.id = n.user_id AND u.role = 'admin' AND u.blocked_at IS NULL AND u.deleted_at IS NULL
WHERE n.finished_at IS NULL AND NOT n.dry_run
ORDER BY n.user_id, n.id;

-- name: MarktplaatsSessionCounts :many
-- A row without a session (#75 made it alone, or it was disconnected) counts
-- as needs_login, whatever its status says.
SELECT CASE WHEN sealed IS NULL AND status IN ('ok', 'challenged', 'rate_limited') THEN 'needs_login' ELSE status END::text AS status,
  count(*)::bigint AS n
FROM marktplaats_sessions GROUP BY 1;

-- name: BuyerActionCounts :many
-- The buyer's actions finished in the last day, by kind and status.
SELECT kind, status, count(*)::bigint AS n FROM buyer_actions
WHERE finished_at > sqlc.arg(since)::timestamptz AND status IN ('sent', 'failed')
GROUP BY kind, status;

-- name: SessionNoticesToSend :many
-- Stopped sessions the user wasn't told of yet, in chats that can be sent to.
SELECT m.user_id, m.status, m.version, c.chat_id, u.language FROM marktplaats_sessions m
JOIN users u ON u.id = m.user_id AND u.deleted_at IS NULL
JOIN telegram_chats c ON c.user_id = m.user_id
WHERE m.status <> 'ok' AND m.notified_at IS NULL
  AND c.blocked_at IS NULL AND (c.retry_at IS NULL OR c.retry_at <= sqlc.arg(now)::timestamptz)
ORDER BY m.status_at
LIMIT 20;

-- name: ConnectMarktplaatsSession :one
-- A new session for the account (#74), replacing what was there: status ok,
-- its own Marktplaats user ID not known yet. Returns the new version. The
-- version starts at the clock in microseconds, so a row deleted and connected
-- again never takes a version a late write still holds.
INSERT INTO marktplaats_sessions (user_id, status, detail, sealed, mp_user_id, version, connected_at, status_at, notified_at, updated_at, used_at)
VALUES (@user_id, 'ok', '', @sealed, '', floor(extract(epoch FROM clock_timestamp()) * 1000000)::bigint,
  sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz, NULL, sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz)
ON CONFLICT (user_id) DO UPDATE SET
  status = 'ok', detail = '', sealed = excluded.sealed, mp_user_id = '',
  version = greatest(marktplaats_sessions.version + 1, excluded.version),
  connected_at = excluded.connected_at, status_at = excluded.status_at, notified_at = NULL,
  updated_at = excluded.updated_at, used_at = excluded.used_at
RETURNING version;

-- name: SaveMarktplaatsSessionState :one
-- Stores a session after requests: its cookies may have rotated. Nothing when
-- the row is gone, stopped, or another write came first (no row returned).
UPDATE marktplaats_sessions SET
  sealed = @sealed, version = version + 1, used_at = sqlc.arg(now)::timestamptz, updated_at = sqlc.arg(now)::timestamptz
WHERE user_id = @user_id AND version = @version AND status NOT IN ('needs_login', 'blocked') AND sealed IS NOT NULL
RETURNING version;

-- name: ReserveMarktplaatsSessionRequest :one
-- Counts one request before it goes out, when the connection is still the
-- one read and the day's cap (0: none) isn't reached. No row: capped, or the
-- session went or was replaced. The version stays: a count is no change of
-- the session.
UPDATE marktplaats_sessions SET
  requests_today = CASE WHEN requests_on = @today::date THEN requests_today ELSE 0 END + 1,
  requests_on = @today::date
WHERE user_id = @user_id AND connected_at = sqlc.arg(connection)::timestamptz AND sealed IS NOT NULL
  AND (sqlc.arg(day_cap)::integer = 0 OR CASE WHEN requests_on = @today::date THEN requests_today ELSE 0 END < sqlc.arg(day_cap)::integer)
RETURNING requests_today;

-- name: DisconnectMarktplaatsSession :one
-- Forgets the session at once and keeps the row (its requests of the day
-- and its version go on): needs_login, already told, since the user did it.
-- No row: there was no session.
UPDATE marktplaats_sessions SET
  sealed = NULL, status = 'needs_login', detail = 'disconnected', connected_at = NULL, mp_user_id = '',
  version = version + 1, status_at = sqlc.arg(now)::timestamptz, notified_at = sqlc.arg(now)::timestamptz,
  updated_at = sqlc.arg(now)::timestamptz
WHERE user_id = @user_id AND sealed IS NOT NULL
RETURNING version;

-- name: DeleteMarktplaatsSession :execrows
-- With the account.
DELETE FROM marktplaats_sessions WHERE user_id = @user_id;

-- name: LockMarktplaatsSessionTx :exec
-- LockMarktplaatsSession for the transaction: waits for a request under way
-- on the account's session to end.
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(user_id)::uuid::text, 7166560009));

-- name: UserForSessionConnect :one
-- The account a session is connected for, locked against a role change or a
-- delete until the transaction ends.
SELECT role, (deleted_at IS NOT NULL)::boolean AS deleted, (blocked_at IS NOT NULL)::boolean AS blocked
FROM users WHERE id = @id FOR UPDATE;

-- name: MarktplaatsSessionsToKeepAlive :many
-- Usable sessions nothing used since before.
SELECT user_id FROM marktplaats_sessions
WHERE status = 'ok' AND sealed IS NOT NULL AND (used_at IS NULL OR used_at < @before)
ORDER BY used_at NULLS FIRST
LIMIT 100;

-- name: MarktplaatsSessionIDs :many
-- Every sealed session, for reseal and the startup check.
SELECT user_id FROM marktplaats_sessions WHERE sealed IS NOT NULL ORDER BY user_id;

-- name: MarktplaatsSessionSealedForUpdate :one
SELECT sealed FROM marktplaats_sessions WHERE user_id = @user_id FOR UPDATE;

-- name: ResealMarktplaatsSession :exec
UPDATE marktplaats_sessions SET sealed = @sealed, version = version + 1 WHERE user_id = @user_id;

-- name: MarktplaatsSessionsSealed :many
-- Every sealed session, without locks, for the metrics.
SELECT user_id, sealed FROM marktplaats_sessions WHERE sealed IS NOT NULL;

-- name: TryLockSessionKeeper :one
-- One web copy keeps the sessions alive at a time; held by the connection until UnlockSessionKeeper.
SELECT pg_try_advisory_lock(7166560007);

-- name: UnlockSessionKeeper :exec
SELECT pg_advisory_unlock(7166560007);

-- name: LockMarktplaatsSession :exec
-- One request at a time on an account's session, across web copies; held by
-- the connection until UnlockMarktplaatsSession.
SELECT pg_advisory_lock(hashtextextended(sqlc.arg(user_id)::uuid::text, 7166560009));

-- name: UnlockMarktplaatsSession :exec
SELECT pg_advisory_unlock(hashtextextended(sqlc.arg(user_id)::uuid::text, 7166560009));

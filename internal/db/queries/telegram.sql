-- name: TelegramChatOfUser :one
SELECT * FROM telegram_chats WHERE user_id = @user_id;

-- name: TelegramChatOwner :one
-- The account a chat is linked to.
SELECT c.user_id, u.email, u.language FROM telegram_chats c JOIN users u ON u.id = c.user_id
WHERE c.chat_id = @chat_id;

-- name: TelegramAccount :one
SELECT email, language FROM users WHERE id = @id;

-- name: SaveTelegramChat :exec
-- Links a chat to an account, or the account to another chat.
INSERT INTO telegram_chats (user_id, chat_id, first_name, linked_at)
VALUES (@user_id, @chat_id, @first_name, @linked_at)
ON CONFLICT (user_id) DO UPDATE SET
  chat_id = excluded.chat_id, first_name = excluded.first_name, linked_at = excluded.linked_at,
  blocked_at = NULL, retry_at = NULL;

-- name: DeleteTelegramChat :execrows
DELETE FROM telegram_chats WHERE user_id = @user_id;

-- name: DeleteAllTelegramChats :many
-- For another bot: it can't reach the chats of the old one.
DELETE FROM telegram_chats RETURNING user_id;

-- name: BlockTelegramChat :one
UPDATE telegram_chats SET blocked_at = @blocked_at WHERE chat_id = @chat_id RETURNING user_id;

-- name: UnblockTelegramChat :one
UPDATE telegram_chats SET blocked_at = NULL, retry_at = NULL WHERE chat_id = @chat_id RETURNING user_id;

-- name: CountTelegramTest :one
-- Counts a test message and returns how many there were this hour. No row means
-- the account has no chat it can send to.
UPDATE telegram_chats SET
  test_count = CASE WHEN test_window_at IS NULL OR test_window_at <= @window_start::timestamptz THEN 1 ELSE test_count + 1 END,
  test_window_at = CASE WHEN test_window_at IS NULL OR test_window_at <= @window_start::timestamptz THEN @now::timestamptz ELSE test_window_at END
WHERE user_id = @user_id AND blocked_at IS NULL
RETURNING chat_id, test_count;

-- name: DelayTelegramChat :exec
-- Telegram asked to wait, or refused a message to this chat.
UPDATE telegram_chats SET retry_at = @retry_at WHERE chat_id = @chat_id;

-- name: UserHasAlertChat :one
-- Whether an account's alerts can go somewhere: a chat, or email (#33).
SELECT coalesce(EXISTS (SELECT FROM telegram_chats WHERE user_id = @user_id AND blocked_at IS NULL)
  OR EXISTS (SELECT FROM users WHERE id = @user_id AND alert_email), false)::boolean AS ready;

-- name: WatchHasAlertChat :one
-- Whether the alerts of a watch's account can go somewhere: a chat, or email (#33).
SELECT coalesce(EXISTS (
  SELECT FROM watches w JOIN telegram_chats c ON c.user_id = w.user_id
  WHERE w.id = @id AND c.blocked_at IS NULL)
  OR EXISTS (SELECT FROM watches w JOIN users u ON u.id = w.user_id WHERE w.id = @id AND u.alert_email), false)::boolean AS ready;

-- name: CountTelegramChats :one
SELECT count(*) AS linked, count(blocked_at) AS blocked FROM telegram_chats;

-- name: TurnAlertsOnForUser :exec
-- Linking turns alerts on for the account's products with a maximum price. The
-- new revision makes a check or a save that read the old settings start over.
UPDATE watches SET alerts_enabled = true, revision = revision + 1
WHERE user_id = @user_id AND archived_at IS NULL AND NOT alerts_enabled AND alert_max_cents IS NOT NULL;

-- name: TurnAlertsOffForUser :exec
-- Archived products too, so restoring one doesn't bring its alerts back.
UPDATE watches SET alerts_enabled = false, revision = revision + 1
WHERE user_id = @user_id AND alerts_enabled;

-- name: CancelPendingAlertsOfUser :exec
UPDATE alerts SET state = 'cancelled', finished_at = @finished_at
WHERE state = 'pending' AND watch_id IN (SELECT id FROM watches WHERE user_id = @user_id);

-- name: AlertProductsOfUser :many
-- What the bot says it will send alerts for.
SELECT query, alert_max_cents FROM watches
WHERE user_id = @user_id AND archived_at IS NULL AND alerts_enabled
ORDER BY query, id;

-- name: EmptySharedTelegramChat :exec
-- The previous release sends every alert to this chat without looking at the
-- owner, so after a rollback it must have nothing to send them to.
UPDATE telegram_credentials SET chat_id = '';

-- name: DeleteOldLinkCodes :exec
-- A code older than an hour neither works nor counts for the limit.
DELETE FROM telegram_link_codes WHERE created_at <= @before;

-- name: CountLinkCodes :one
SELECT count(*) FROM telegram_link_codes WHERE user_id = @user_id;

-- name: RetireLinkCodes :exec
-- Only the newest code works.
UPDATE telegram_link_codes SET used_at = @used_at WHERE user_id = @user_id AND used_at IS NULL;

-- name: DeleteLinkCodes :exec
-- For another bot: its links point at the old one.
DELETE FROM telegram_link_codes;

-- name: InsertLinkCode :exec
INSERT INTO telegram_link_codes (code_hash, user_id, created_at, expires_at)
VALUES (@code_hash, @user_id, @created_at, @expires_at);

-- name: PeekLinkCode :one
-- The account of a code that TakeLinkCode would take, without taking it.
SELECT c.user_id FROM telegram_link_codes c
WHERE c.code_hash = @code_hash AND c.used_at IS NULL AND c.expires_at > @now
  AND EXISTS (SELECT 1 FROM users u WHERE u.id = c.user_id AND u.deleted_at IS NULL AND u.blocked_at IS NULL);

-- name: TakeLinkCode :one
-- Uses up a code; no row means it expired, was used or was replaced.
-- A deleted account's codes don't work (#17), and neither do a blocked one's:
-- a block retires them, and this holds a code made by a request that was
-- under way as the block came.
UPDATE telegram_link_codes c SET used_at = @now
WHERE c.code_hash = @code_hash AND c.used_at IS NULL AND c.expires_at > @now
  AND EXISTS (SELECT 1 FROM users u WHERE u.id = c.user_id AND u.deleted_at IS NULL AND u.blocked_at IS NULL)
RETURNING c.user_id;

-- name: TelegramUpdateState :one
SELECT telegram_update_offset, telegram_update_at, telegram_bot_id, telegram_bot_username FROM app_state;

-- name: SetTelegramUpdateOffset :exec
UPDATE app_state SET telegram_update_offset = @update_offset, telegram_update_at = @updated_at;

-- name: SetTelegramBot :exec
UPDATE app_state SET telegram_bot_id = @bot_id, telegram_bot_username = @username;

-- name: TryLockTelegramUpdates :one
-- One web copy reads Telegram's updates at a time; held by the connection until
-- UnlockTelegramUpdates.
SELECT pg_try_advisory_lock(7166560003);

-- name: UnlockTelegramUpdates :exec
SELECT pg_advisory_unlock(7166560003);

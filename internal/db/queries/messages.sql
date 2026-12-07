-- name: InsertSellerDraft :exec
-- One draft per listing, and none while drafting is paused.
INSERT INTO seller_messages (watch_id, item_id, title, url, body, created_at, expires_at, watch_revision)
SELECT @watch_id, @item_id, @title, @url, @body, @created_at, @expires_at, w.revision
FROM watches w, app_state st
WHERE w.id = @watch_id AND NOT st.messaging_paused
ON CONFLICT (item_id) DO NOTHING;

-- name: SellerMessages :many
-- The 50 newest messages before the @before cursor (or the newest), of one
-- watch or of all. A draft past its expiry shows as expired.
SELECT id, watch_id, item_id, title, url, body, created_at, expires_at,
  (CASE WHEN state = 'draft' AND expires_at <= @now THEN 'expired' ELSE state END)::text AS state, reason
FROM seller_messages
WHERE (sqlc.narg(watch_id)::uuid IS NULL OR watch_id = sqlc.narg(watch_id))
  AND (sqlc.narg(before)::uuid IS NULL OR id < sqlc.narg(before))
ORDER BY id DESC
LIMIT 50;

-- name: CancelWatchDrafts :exec
UPDATE seller_messages SET state = 'cancelled', reason = @reason WHERE watch_id = @watch_id AND state = 'draft';

-- name: CancelAllDrafts :exec
UPDATE seller_messages SET state = 'cancelled', reason = @reason WHERE state = 'draft';

-- name: CancelDraft :execrows
UPDATE seller_messages SET state = 'cancelled', reason = 'Cancelled by you'
WHERE id = @id AND state = 'draft' AND expires_at > @now;

-- name: MessagingPaused :one
SELECT messaging_paused FROM app_state;

-- name: SetMessagingPaused :exec
UPDATE app_state SET messaging_paused = @paused;

-- name: TelegramRetryAt :one
SELECT telegram_retry_at FROM app_state;

-- name: SetTelegramRetry :exec
UPDATE app_state SET telegram_retry_at = @retry_at;

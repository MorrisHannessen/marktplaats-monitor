-- Alerts by email, and what's new for get_updates (#33). See 00019_email_alerts.sql.

-- name: TryLockAlertMailer :one
-- One web copy emails alerts at a time; held by the connection until UnlockAlertMailer.
SELECT pg_try_advisory_lock(7166560005);

-- name: UnlockAlertMailer :exec
SELECT pg_advisory_unlock(7166560005);

-- name: AccountsToEmailAlerts :many
-- Accounts with email alerts that have an alert to email and whose last alert
-- email went out before sent_before. has_chat: a linked Telegram chat, which
-- checks a pending alert first.
SELECT u.id, u.email, u.language, u.alert_email_since,
  EXISTS (SELECT 1 FROM telegram_chats c WHERE c.user_id = u.id AND c.blocked_at IS NULL) AS has_chat
FROM users u
WHERE u.alert_email AND u.deleted_at IS NULL AND u.blocked_at IS NULL
  AND (u.alert_email_sent_at IS NULL OR u.alert_email_sent_at <= @sent_before)
  AND EXISTS (
    SELECT 1 FROM alerts a JOIN watches w ON w.id = a.watch_id
    WHERE w.user_id = u.id AND w.alerts_enabled AND w.archived_at IS NULL
      AND (w.locked_until IS NULL OR w.locked_until <= @now)
      AND a.emailed_at IS NULL AND a.state <> 'cancelled'
      AND (a.state <> 'pending' OR a.created_at <= @telegram_before OR NOT EXISTS (SELECT 1 FROM telegram_chats c WHERE c.user_id = u.id AND c.blocked_at IS NULL))
      AND a.created_at >= u.alert_email_since AND a.created_at > @oldest)
ORDER BY u.alert_email_sent_at NULLS FIRST, u.id
LIMIT 50;

-- name: AlertsToEmail :many
-- An account's alerts that no email carried yet, oldest first, with the price
-- each watch saw last.
SELECT a.watch_id, a.event_key, a.item_id, a.state, a.search_key, a.price_cents, a.price_type, a.created_at,
  l.price_cents AS current_price_cents, l.price_type AS current_price_type, l.distance_m AS current_distance_m
FROM alerts a
JOIN watches w ON w.id = a.watch_id
JOIN watch_listings l ON l.watch_id = a.watch_id AND l.item_id = a.item_id
WHERE w.user_id = @user_id AND w.alerts_enabled AND w.archived_at IS NULL
  AND (w.locked_until IS NULL OR w.locked_until <= @now)
  AND a.emailed_at IS NULL AND a.state <> 'cancelled'
  -- A pending alert of an account with a chat waits for Telegram, which
  -- checks it first, but not past telegram_before: Telegram may be down.
  AND (a.state <> 'pending' OR a.created_at <= @telegram_before OR NOT EXISTS (SELECT 1 FROM telegram_chats c WHERE c.user_id = w.user_id AND c.blocked_at IS NULL))
  AND a.created_at >= @since AND a.created_at > @oldest
ORDER BY a.created_at, a.event_key
LIMIT 50;

-- name: CancelHeldEmailAlerts :exec
-- The email budget held an account's alert email back (#106): its pending
-- alerts that only email would deliver, without a Telegram chat, and that
-- will be too old for the next one, are cancelled instead of left waiting.
UPDATE alerts a SET state = 'cancelled', finished_at = @now
WHERE a.state = 'pending' AND a.emailed_at IS NULL AND a.created_at <= @before
  AND a.watch_id IN (SELECT w.id FROM watches w WHERE w.user_id = @user_id)
  AND NOT EXISTS (SELECT 1 FROM telegram_chats c WHERE c.user_id = @user_id AND c.blocked_at IS NULL);

-- name: MarkAlertEmailed :exec
UPDATE alerts SET emailed_at = @now WHERE watch_id = @watch_id AND event_key = @event_key;

-- name: AlertEmailSent :exec
UPDATE users SET alert_email_sent_at = @now WHERE id = @id;

-- name: SetAlertEmail :exec
-- Turning it on starts from now: what waited before isn't emailed.
-- Turning it on again while it is on changes nothing.
UPDATE users SET alert_email = @alert_email,
  alert_email_since = CASE WHEN @alert_email::boolean AND NOT alert_email THEN @now::timestamptz ELSE alert_email_since END
WHERE id = @id;

-- name: UserAlertSettings :one
SELECT alert_email,
  EXISTS (SELECT 1 FROM telegram_chats c WHERE c.user_id = @id AND c.blocked_at IS NULL) AS has_chat
FROM users WHERE id = @id;

-- name: UpdatesSeen :one
SELECT updates_seen_at FROM users WHERE id = @id;

-- name: SetUpdatesSeen :exec
-- Never back: a slower get_updates can't undo a later one (#111).
UPDATE users SET updates_seen_at = GREATEST(updates_seen_at, @now) WHERE id = @id;

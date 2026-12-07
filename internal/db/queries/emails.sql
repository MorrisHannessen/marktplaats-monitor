-- The outbox (#16): requests add emails, and one web copy sends them.

-- name: QueueEmail :one
INSERT INTO emails (user_id, address, kind, subject, text_body, html_body, created_at, expires_at, next_attempt_at)
VALUES (@user_id, @address, @kind, @subject, @text_body, @html_body, @created_at, @expires_at, @created_at)
RETURNING id;

-- name: ClaimDueEmail :one
-- The email that has waited longest of those due, held until @held_until: a
-- copy that stops while sending doesn't keep it, it goes out after that.
UPDATE emails SET attempts = attempts + 1, next_attempt_at = @held_until
WHERE id = (
  SELECT e.id FROM emails e
  WHERE e.sent_at IS NULL AND e.failed_at IS NULL AND e.next_attempt_at <= @now AND e.expires_at > @now
  ORDER BY e.next_attempt_at, e.id
  LIMIT 1
  FOR UPDATE SKIP LOCKED
)
RETURNING id, user_id, address, reply_to, kind, subject, text_body, html_body, attempts;

-- name: EmailSent :exec
-- Sent: the content goes, so a reset link doesn't stay in the database, and
-- neither does a visitor's address from the contact form.
UPDATE emails SET sent_at = @now, subject = '', text_body = '', html_body = '', reply_to = NULL, last_error = '' WHERE id = @id;

-- name: EmailFailed :exec
UPDATE emails SET next_attempt_at = @next_attempt_at, last_error = @error WHERE id = @id;

-- name: GiveUpEmail :exec
-- An email the provider will never take, such as an address it can't parse:
-- given up at once, and emptied.
UPDATE emails SET failed_at = @now, subject = '', text_body = '', html_body = '', reply_to = NULL, last_error = @error WHERE id = @id;

-- name: ExpireEmails :execrows
-- Emails that weren't sent before they expired are given up, and emptied.
UPDATE emails SET failed_at = @now, subject = '', text_body = '', html_body = '', reply_to = NULL,
  last_error = CASE WHEN last_error = '' THEN 'expired' ELSE last_error END
WHERE sent_at IS NULL AND failed_at IS NULL AND expires_at <= @now;

-- name: DeleteOldEmails :exec
DELETE FROM emails WHERE created_at < @before;

-- name: CountUserEmailsOfKind :one
-- How many emails of @kind an account got since @since (#106).
SELECT count(*) FROM emails WHERE user_id = @user_id AND kind = @kind AND created_at > @since;

-- name: TryLockMailer :one
-- One web copy sends email at a time; held by the connection until UnlockMailer.
SELECT pg_try_advisory_lock(7166560004);

-- name: UnlockMailer :exec
SELECT pg_advisory_unlock(7166560004);

-- The email budget (#106), a row per hour.

-- name: MailBudgetUsed :one
-- Queued in the hour from @hour, and in the hours from @since on: the 24
-- whole hours before this one and this one, so never less than 24 hours.
SELECT
  coalesce((SELECT b.sent FROM mail_budget b WHERE b.starts_at = @hour::timestamptz), 0)::bigint AS hour_sent,
  coalesce((SELECT sum(b.sent) FROM mail_budget b WHERE b.starts_at >= @since::timestamptz), 0)::bigint AS day_sent,
  coalesce((SELECT sum(b.refused) FROM mail_budget b WHERE b.starts_at >= @since::timestamptz), 0)::bigint AS day_refused,
  coalesce((SELECT sum(b.alerts_held) FROM mail_budget b WHERE b.starts_at >= @since::timestamptz), 0)::bigint AS day_alerts_held;

-- name: LockMailBudget :exec
-- One lock for the whole budget, held until the transaction ends: queuers
-- take turns, so the counts they read are the counts they add to, also when
-- two of them are on either side of the hour.
SELECT pg_advisory_xact_lock(7166560106);

-- name: AddMailBudgetSent :exec
INSERT INTO mail_budget (starts_at, sent) VALUES (@hour, 1)
ON CONFLICT (starts_at) DO UPDATE SET sent = mail_budget.sent + 1;

-- name: AddMailBudgetRefused :exec
INSERT INTO mail_budget (starts_at, refused) VALUES (@hour, sqlc.arg(n)::integer)
ON CONFLICT (starts_at) DO UPDATE SET refused = mail_budget.refused + sqlc.arg(n)::integer;

-- name: AddMailAlertsHeld :exec
INSERT INTO mail_budget (starts_at, alerts_held) VALUES (@hour, sqlc.arg(n)::integer)
ON CONFLICT (starts_at) DO UPDATE SET alerts_held = mail_budget.alerts_held + sqlc.arg(n)::integer;

-- name: DeleteOldMailBudget :exec
DELETE FROM mail_budget WHERE starts_at < @before;

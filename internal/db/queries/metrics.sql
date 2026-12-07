-- name: MetricsOldestSendableAlert :one
-- For /metrics (#28): how many seconds the alert that has waited longest has
-- waited, 0 for none, of those the sender can send (WatchesWithPendingAlerts).
-- An alert for an account without a chat, or with alerts off, waits by design
-- and does not count. A watch a scraper is checking does count: its lock ends
-- within minutes, well inside the alert rule's 15.
SELECT coalesce(extract(epoch FROM sqlc.arg(now)::timestamptz - min(a.created_at)), 0)::float8 AS waited
FROM alerts a
JOIN watches w ON w.id = a.watch_id
JOIN telegram_chats c ON c.user_id = w.user_id
JOIN users u ON u.id = w.user_id
WHERE a.state = 'pending' AND w.alerts_enabled AND w.archived_at IS NULL AND u.blocked_at IS NULL
  AND c.blocked_at IS NULL AND (c.retry_at IS NULL OR c.retry_at <= now());

-- name: MetricsOldestEmail :one
-- For /metrics (#28): how many seconds the unsent email that has waited longest
-- has waited, 0 for none.
SELECT coalesce(extract(epoch FROM sqlc.arg(now)::timestamptz - min(created_at)), 0)::float8 AS waited
FROM emails
WHERE sent_at IS NULL AND failed_at IS NULL AND expires_at > now();

-- name: MetricsFailedEmails :one
-- For /metrics (#28): how many emails gave up since then.
SELECT count(*) FROM emails WHERE failed_at > sqlc.arg(since)::timestamptz;

-- name: MetricsBuyerEvents :many
-- For /metrics (#78): what the AI buyer did since then, by kind. The buyer
-- worker isn't scraped, so this counts its trail in the database.
SELECT kind, count(*)::bigint AS n FROM negotiation_events
WHERE actor = 'ai' AND at > sqlc.arg(since)::timestamptz
GROUP BY kind;

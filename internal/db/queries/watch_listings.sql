-- name: WatchListingsByItem :many
SELECT * FROM watch_listings WHERE watch_id = @watch_id AND item_id = ANY(@item_ids::text[]);

-- name: InsertWatchListing :exec
INSERT INTO watch_listings (watch_id, item_id, first_seen_at, last_seen_at, price_cents, price_type, distance_m, alert_anchor_cents)
VALUES (@watch_id, @item_id, @seen_at, @seen_at, @price_cents, @price_type, @distance_m, @price_cents);

-- name: UpdateWatchListing :exec
UPDATE watch_listings
SET last_seen_at = @seen_at, price_cents = @price_cents, price_type = @price_type, distance_m = @distance_m
WHERE watch_id = @watch_id AND item_id = @item_id;

-- name: SetAlertAnchor :exec
UPDATE watch_listings SET alert_anchor_cents = @alert_anchor_cents WHERE watch_id = @watch_id AND item_id = @item_id;

-- name: WatchListingsPage :many
-- The products list: newest first.
SELECT * FROM watch_listings WHERE watch_id = @watch_id
ORDER BY first_seen_at DESC, item_id
LIMIT @row_limit OFFSET @row_offset;

-- name: GetWatchSearch :one
SELECT * FROM watch_searches WHERE watch_id = @watch_id AND search_key = @search_key;

-- name: AddWatchSearch :exec
-- Records the baseline of a search the first time it completes.
INSERT INTO watch_searches (watch_id, search_key, baseline_at) VALUES (@watch_id, @search_key, @baseline_at)
ON CONFLICT (watch_id, search_key) DO NOTHING;

-- name: AdvanceDiscovery :exec
-- Moves a price-first watch on to its next search window.
INSERT INTO watch_searches (watch_id, search_key, baseline_at, discovery_turn) VALUES (@watch_id, @search_key, @baseline_at, 1)
ON CONFLICT (watch_id, search_key) DO UPDATE SET discovery_turn = (watch_searches.discovery_turn + 1) % 6;

-- name: InsertAlert :execrows
-- Queues an alert; a repeated event (same event_key) is ignored.
INSERT INTO alerts (watch_id, item_id, kind, event_key, search_key, price_cents, price_type, created_at)
VALUES (@watch_id, @item_id, @kind, @event_key, @search_key, @price_cents, @price_type, @created_at)
ON CONFLICT (watch_id, event_key) DO NOTHING;

-- name: PendingAlerts :many
-- Up to 20 alerts waiting to be sent, oldest first, or cheapest first (by the
-- price the watch last saw) for a price-first watch.
SELECT a.*, l.price_cents AS current_price_cents, l.price_type AS current_price_type, l.distance_m AS current_distance_m
FROM alerts a JOIN watch_listings l ON l.watch_id = a.watch_id AND l.item_id = a.item_id
WHERE a.watch_id = @watch_id AND a.state = 'pending'
ORDER BY CASE WHEN @price_first::boolean THEN l.price_cents END NULLS FIRST, a.created_at, a.event_key
LIMIT 20;

-- name: WatchesWithPendingAlerts :many
-- The watches with alerts waiting to be sent, longest waiting first, and the
-- chat of their account. A watch a scraper is checking waits until its seller,
-- photo and AI checks are done, so the alerts carry their scam risk. A chat that
-- blocked the bot or has to wait is left out, and so is a blocked account.
SELECT a.watch_id, c.chat_id
FROM alerts a
JOIN watches w ON w.id = a.watch_id
JOIN telegram_chats c ON c.user_id = w.user_id
JOIN users u ON u.id = w.user_id
WHERE a.state = 'pending' AND w.alerts_enabled AND w.archived_at IS NULL AND u.blocked_at IS NULL
  AND (w.locked_until IS NULL OR w.locked_until <= now())
  AND c.blocked_at IS NULL AND (c.retry_at IS NULL OR c.retry_at <= @now::timestamptz)
GROUP BY a.watch_id, c.chat_id
ORDER BY min(a.created_at), a.watch_id;

-- name: LockPendingAlert :execrows
-- Locks a pending alert while it is sent, so another web copy skips it; no row
-- means it was sent, cancelled or is being sent elsewhere.
SELECT 1 FROM alerts WHERE watch_id = @watch_id AND event_key = @event_key AND state = 'pending'
FOR UPDATE SKIP LOCKED;

-- name: TryLockSender :one
-- One web copy sends alerts at a time, so Telegram's pacing holds; held by the
-- connection until UnlockSender.
SELECT pg_try_advisory_lock(7166560002);

-- name: UnlockSender :exec
SELECT pg_advisory_unlock(7166560002);

-- name: FinishAlert :exec
UPDATE alerts SET state = @state, finished_at = @finished_at
WHERE watch_id = @watch_id AND event_key = @event_key AND state = 'pending';

-- name: CancelPendingAlerts :exec
UPDATE alerts SET state = 'cancelled', finished_at = @finished_at WHERE watch_id = @watch_id AND state = 'pending';

-- name: UpsertWatchDeal :exec
-- best_price_cents keeps the lowest price; LEAST ignores a NULL.
INSERT INTO watch_deals (watch_id, search_key, item_id, first_seen_at, last_seen_at, best_price_cents)
VALUES (@watch_id, @search_key, @item_id, @seen_at, @seen_at, @best_price_cents)
ON CONFLICT (watch_id, search_key, item_id) DO UPDATE SET
  last_seen_at = excluded.last_seen_at,
  best_price_cents = LEAST(watch_deals.best_price_cents, excluded.best_price_cents);

-- name: LoadDeals :many
-- A watch's deal list under its current search settings: listings seen in the
-- comparison window, and saved ones, most recently seen first.
SELECT d.item_id, d.first_seen_at, d.last_seen_at, d.best_price_cents, d.saved_at, d.saved_reason,
       l.price_cents, l.price_type, l.distance_m
FROM watch_deals d JOIN watch_listings l ON l.watch_id = d.watch_id AND l.item_id = d.item_id
WHERE d.watch_id = @watch_id AND d.search_key = @search_key AND (d.last_seen_at >= @since OR d.saved_at IS NOT NULL)
ORDER BY d.last_seen_at DESC, d.item_id
LIMIT @row_limit;

-- name: DealHistory :many
-- The price history of a watch under its current search settings: every
-- listing seen since the chart starts, saved or not, most recently seen first.
-- LoadDeals keeps unsaved listings for a week only.
SELECT d.item_id, d.first_seen_at, d.last_seen_at, d.best_price_cents, d.saved_at, d.saved_reason,
       l.price_cents, l.price_type, l.distance_m
FROM watch_deals d JOIN watch_listings l ON l.watch_id = d.watch_id AND l.item_id = d.item_id
WHERE d.watch_id = @watch_id AND d.search_key = @search_key AND d.last_seen_at >= @since
ORDER BY d.last_seen_at DESC, d.item_id
LIMIT @row_limit;

-- name: SaveDeal :exec
UPDATE watch_deals SET saved_at = @saved_at, saved_reason = @saved_reason
WHERE watch_id = @watch_id AND search_key = @search_key AND item_id = @item_id;

-- name: SavedDealsToCheck :many
-- Fresh saved deals, cheapest first: candidates for the scam checks.
SELECT d.item_id, l.price_cents, l.price_type, l.distance_m
FROM watch_deals d JOIN watch_listings l ON l.watch_id = d.watch_id AND l.item_id = d.item_id
WHERE d.watch_id = @watch_id AND d.search_key = @search_key AND d.saved_at IS NOT NULL AND d.last_seen_at >= @since
ORDER BY d.best_price_cents NULLS FIRST, d.item_id
LIMIT 50;

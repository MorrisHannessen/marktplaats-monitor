-- The AI buyer's switches, stops, caps and notices (#83).

-- name: LockBuyerSwitch :one
-- Holds the account's switch row until the caller commits: a start, a step
-- that queues, a yes and a stop take it, so the caps and the stop are
-- checked one at a time per account. No row: off.
SELECT enabled_at, stopped_at FROM buyer_switches WHERE user_id = @user_id FOR UPDATE;

-- name: BuyerSwitch :one
SELECT enabled_at, enabled_by, stopped_at, stopped_via, updated_at FROM buyer_switches WHERE user_id = @user_id;

-- name: EnsureBuyerSwitch :exec
-- Makes the account's switch row (off), so it can be locked.
INSERT INTO buyer_switches (user_id, updated_at) VALUES (@user_id, @now) ON CONFLICT (user_id) DO NOTHING;

-- name: SetBuyerEnabled :exec
UPDATE buyer_switches SET enabled_at = sqlc.narg(enabled_at), enabled_by = sqlc.narg(enabled_by), updated_at = @now
WHERE user_id = @user_id;

-- name: SetBuyerStopped :exec
UPDATE buyer_switches SET stopped_at = sqlc.narg(stopped_at), stopped_via = @stopped_via, updated_at = @now
WHERE user_id = @user_id;

-- name: BuyerStoppedForAll :one
-- The stop for everyone. A start or a step reads it under a share lock, so a
-- stop for everyone waits for them, and they for it.
SELECT buyer_stopped_at FROM app_state FOR SHARE;

-- name: LockBuyerStoppedForAll :one
SELECT buyer_stopped_at FROM app_state FOR UPDATE;

-- name: SetBuyerStoppedForAll :exec
UPDATE app_state SET buyer_stopped_at = sqlc.narg(stopped_at), buyer_stopped_by = sqlc.narg(stopped_by);

-- name: BuyerOn :one
-- Whether the buyer may act for the account now (the buyer_on view).
SELECT EXISTS (SELECT FROM buyer_on WHERE user_id = @user_id)::boolean AS on;

-- name: BuyerEnabledAccounts :many
SELECT user_id FROM buyer_switches WHERE enabled_at IS NOT NULL ORDER BY user_id;

-- name: LockWatchBuyerPause :one
-- The product's pause, holding the product against a change of it. NO KEY:
-- a negotiation of the product updated twice in one transaction checks its
-- foreign key with FOR KEY SHARE, which FOR UPDATE would block (a deadlock
-- with a stop that holds that negotiation).
SELECT buyer_paused_at FROM watches WHERE id = @id AND user_id = sqlc.arg(owner)::uuid AND archived_at IS NULL FOR NO KEY UPDATE;

-- name: SetWatchBuyerPaused :exec
UPDATE watches SET buyer_paused_at = sqlc.narg(paused_at) WHERE id = @id;

-- name: SetNegotiationPause :exec
-- Pauses or un-pauses a negotiation, with why.
UPDATE negotiations SET paused_at = sqlc.narg(paused_at), pause_reason = sqlc.narg(pause_reason), updated_at = @now WHERE id = @id;

-- name: OpenNegotiationsOfWatch :many
SELECT id FROM negotiations WHERE watch_id = @watch_id AND finished_at IS NULL ORDER BY id;

-- name: AllOpenNegotiations :many
SELECT id FROM negotiations WHERE finished_at IS NULL ORDER BY id;

-- name: PausedNegotiationsOf :many
-- An account's open negotiations paused for a stop, its product's pause, the
-- stop for everyone or the switch: what a resume looks at. All accounts with
-- an empty user_id.
SELECT n.id FROM negotiations n
WHERE (sqlc.arg(user_id)::text = '' OR n.user_id::text = sqlc.arg(user_id)::text)
  AND n.finished_at IS NULL AND n.paused_at IS NOT NULL AND n.pause_reason IN ('stop', 'product', 'all', 'off')
ORDER BY n.id;

-- name: CountOpenNegotiations :one
SELECT count(*) FROM negotiations WHERE user_id = @user_id AND finished_at IS NULL;

-- name: CountSentToday :one
-- What the account sent of each kind since since, as the claim counts it:
-- not what failed before it reached Marktplaats (expired, stopped, cap).
SELECT count(*) FILTER (WHERE kind = 'message')::bigint AS messages, count(*) FILTER (WHERE kind = 'bid')::bigint AS bids
FROM buyer_actions a WHERE a.user_id = @user_id AND a.finished_at > sqlc.arg(since)::timestamptz
  AND (a.status = 'sent' OR a.status = 'failed' AND a.error NOT IN ('expired', 'stopped', 'cap'));

-- name: CommittedCents :many
-- The money each of an account's negotiations committed since since: the
-- higher of its highest bid that was sent, is being sent or may have gone
-- out (unsure), taken back or not (Marktplaats may have accepted it before),
-- and the agreed price. While the negotiation is open, every such bid and
-- the agreed price count, however old (#71 Q15: every open bid counts); a
-- finished one counts them when made, agreed or finished since.
-- This is #93's open Q1 ("every bid counts as money"); store.committed is
-- the one place that reads it. A dry run moves no money and counts for none.
SELECT n.id, greatest(
    coalesce((SELECT max(a.amount_cents) FROM buyer_actions a
      WHERE a.negotiation_id = n.id AND a.kind = 'bid' AND (a.status IN ('sent', 'pending', 'sending') OR a.status = 'failed' AND a.error = 'unsure')
        AND (n.finished_at IS NULL OR a.created_at > sqlc.arg(since)::timestamptz)), 0),
    CASE WHEN n.finished_at IS NULL OR n.finished_at > sqlc.arg(since)::timestamptz
        OR EXISTS (SELECT FROM negotiation_events e WHERE e.negotiation_id = n.id AND e.kind = 'state' AND e.amount_cents IS NOT NULL AND e.at > sqlc.arg(since)::timestamptz)
      THEN coalesce(n.agreed_cents, 0) ELSE 0 END)::bigint AS cents
FROM negotiations n WHERE n.user_id = @user_id AND NOT n.dry_run;

-- name: SendableAction :one
-- Whether a claimed action may still go out now: still this claim's, its
-- negotiation open, not paused, not a dry run, driven by the AI for the AI's
-- own, and its account on.
SELECT a.kind, a.made_by, a.send_key, a.amount_cents, a.user_id, a.negotiation_id,
  (n.finished_at IS NULL AND n.paused_at IS NULL AND NOT n.dry_run AND (a.made_by = 'user' OR n.driver = 'ai')
    AND EXISTS (SELECT FROM buyer_on o WHERE o.user_id = a.user_id))::boolean AS sendable
FROM buyer_actions a JOIN negotiations n ON n.id = a.negotiation_id
WHERE a.id = @id AND a.claim_id = sqlc.arg(claim_id)::uuid AND a.status = 'sending';

-- name: HeldBuyerActions :many
-- Actions still waiting to go out since before: a cap, a stopped session or
-- a rate limit held them. They no longer fit the thread.
SELECT a.id, a.negotiation_id FROM buyer_actions a
WHERE a.status = 'pending' AND a.created_at < @before
ORDER BY a.created_at
LIMIT 100;

-- name: LockHeldBuyerAction :one
SELECT * FROM buyer_actions WHERE id = @id AND status = 'pending' AND created_at < @before FOR UPDATE;

-- name: InsertBuyerNotice :exec
INSERT INTO buyer_notices (user_id, kind, data, created_at) VALUES (@user_id, @kind, @data, @now);

-- name: InsertCapNotice :execrows
-- A cap that was hit is told once a day per cap.
INSERT INTO buyer_notices (user_id, kind, data, created_at)
SELECT @user_id, 'cap_hit', jsonb_build_object('cap', sqlc.arg(cap)::text), @now
WHERE NOT EXISTS (SELECT FROM buyer_notices b WHERE b.user_id = @user_id AND b.kind = 'cap_hit'
  AND b.data->>'cap' = sqlc.arg(cap)::text AND b.created_at > sqlc.arg(since)::timestamptz);

-- name: BuyerLimitNoticesToSend :many
-- Notices not sent yet, to the chat linked to the account when they go out,
-- oldest first; a chat Telegram asked to wait waits.
SELECT n.id, n.user_id, n.kind, n.data, c.chat_id, u.language, w.query AS product FROM buyer_notices n
JOIN users u ON u.id = n.user_id AND u.deleted_at IS NULL
JOIN telegram_chats c ON c.user_id = n.user_id
LEFT JOIN watches w ON w.id::text = n.data->>'watch' AND w.user_id = n.user_id
WHERE n.sent_at IS NULL AND c.blocked_at IS NULL AND (c.retry_at IS NULL OR c.retry_at <= sqlc.arg(now)::timestamptz)
ORDER BY n.created_at, n.id
LIMIT 20;

-- name: DropBuyerNoticesWithoutChat :execrows
-- A notice for an account without a chat that can get it is let go.
UPDATE buyer_notices n SET sent_at = sqlc.arg(now)::timestamptz
WHERE n.sent_at IS NULL AND NOT EXISTS (SELECT FROM telegram_chats c WHERE c.user_id = n.user_id AND c.blocked_at IS NULL);

-- name: MarkBuyerNoticeSent :exec
UPDATE buyer_notices SET sent_at = sqlc.arg(now)::timestamptz WHERE id = @id;

-- name: DeleteOldBuyerNotices :execrows
DELETE FROM buyer_notices WHERE sent_at < sqlc.arg(before)::timestamptz;

-- name: BuyerLimitMetrics :one
SELECT
  (SELECT count(*) FROM buyer_switches WHERE enabled_at IS NOT NULL)::bigint AS enabled,
  (SELECT count(*) FROM buyer_switches WHERE stopped_at IS NOT NULL)::bigint AS stopped,
  (SELECT count(*) FROM app_state WHERE buyer_stopped_at IS NOT NULL)::bigint AS stopped_all,
  (SELECT count(*) FROM watches WHERE buyer_paused_at IS NOT NULL)::bigint AS products_paused,
  (SELECT count(*) FROM buyer_notices WHERE sent_at IS NULL AND created_at < sqlc.arg(late)::timestamptz)::bigint AS notices_late;

-- name: CapsHitDay :many
SELECT (data->>'cap')::text AS cap, count(*)::bigint AS hits FROM buyer_notices
WHERE kind = 'cap_hit' AND created_at > @since GROUP BY 1 ORDER BY 1;

-- name: BuyerStoppedForAllNow :one
-- The stop for everyone, without a lock: for what holds a negotiation the
-- caller locked already (a stop after it locks that negotiation again).
SELECT buyer_stopped_at FROM app_state;

-- name: WatchBuyerPauseNow :one
-- The product's pause, without a lock, as BuyerStoppedForAllNow.
SELECT buyer_paused_at FROM watches WHERE id = @id;

-- name: ShareWatchBuyerPause :one
-- The product's pause, held against a pause until a start commits.
SELECT buyer_paused_at FROM watches WHERE id = @id FOR SHARE;

-- name: HasAIMessage :one
-- Whether the AI already wrote a message in the negotiation that went, goes
-- or would go out: the first one carries the line that it is an AI (#83).
SELECT EXISTS (SELECT FROM buyer_actions WHERE negotiation_id = @negotiation_id AND kind = 'message' AND made_by = 'ai'
  AND status IN ('sent', 'pending', 'sending', 'dry_run'))::boolean;

-- name: NegotiationAccount :one
SELECT user_id, watch_id FROM negotiations WHERE id = @id;

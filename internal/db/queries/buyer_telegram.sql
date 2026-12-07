-- The AI buyer in Telegram (#79); see internal/store/buyer_telegram.go and
-- internal/monitor/buyer_telegram.go. The sender's queries look at every row
-- of a kind each round, capped per chat: fine for the admins that use the
-- buyer until #83.

-- name: BuyerAccountAllowed :one
-- Whether an account may use the AI buyer now: an admin (until #83) that
-- isn't blocked or deleted. Holds the row (FOR SHARE) against a delete, a
-- block or a role change until the caller commits; taken before the
-- negotiation, as an account delete takes them.
SELECT (role = 'admin' AND blocked_at IS NULL AND deleted_at IS NULL)::boolean AS allowed
FROM users WHERE id = @id FOR SHARE;

-- name: LockBuyerChat :one
-- The chat, while it is still linked to the account and doesn't block the
-- bot, held against an unlink or a move until the caller commits.
SELECT chat_id FROM telegram_chats
WHERE chat_id = @chat_id AND user_id = @user_id AND blocked_at IS NULL
FOR SHARE;

-- name: ChatAccount :one
-- The account a chat is linked to, whether the chat blocked the bot, and
-- whether the account may use the AI buyer.
SELECT c.user_id, u.language, (c.blocked_at IS NOT NULL)::boolean AS blocked, c.retry_at,
  (u.role = 'admin' AND u.blocked_at IS NULL AND u.deleted_at IS NULL)::boolean AS buyer
FROM telegram_chats c JOIN users u ON u.id = c.user_id
WHERE c.chat_id = @chat_id;

-- name: ChatIsAccounts :one
SELECT EXISTS (SELECT FROM telegram_chats WHERE chat_id = @chat_id AND user_id = @user_id)::boolean;

-- name: BuyerMessagesToRetire :many
-- Messages to make neutral and forget: their negotiation, question or
-- account was deleted (retention, forget a seller, delete an account), the
-- negotiation's texts were blanked, the chat is no longer the account's, or
-- it linked again. Not in a chat that blocks the bot or must wait. product is
-- "" when the negotiation or the account is gone; language is the row's
-- account's, "" without one.
SELECT id, chat_id, message_id, product, language FROM (
  SELECT m.id, m.chat_id, m.message_id,
    (CASE WHEN u.deleted_at IS NULL THEN coalesce(w.query, '') ELSE '' END)::text AS product,
    coalesce(u.language, '')::text AS language,
    row_number() OVER (PARTITION BY m.chat_id ORDER BY m.id) AS nth
  FROM telegram_buyer_messages m
  LEFT JOIN negotiations n ON n.id = m.negotiation_id
  LEFT JOIN watches w ON w.id = n.watch_id
  LEFT JOIN users u ON u.id = m.user_id
  WHERE (m.not_before IS NULL OR m.not_before <= sqlc.arg(now)::timestamptz)
    AND NOT EXISTS (SELECT FROM telegram_chats b WHERE b.chat_id = m.chat_id
      AND (b.blocked_at IS NOT NULL OR b.retry_at > sqlc.arg(now)::timestamptz))
    AND (m.negotiation_id IS NULL OR m.user_id IS NULL OR m.kind = 'question' AND m.approval_id IS NULL
      OR n.texts_cleared_at IS NOT NULL OR u.deleted_at IS NOT NULL
      OR NOT EXISTS (SELECT FROM telegram_chats c WHERE c.user_id = m.user_id AND c.chat_id = m.chat_id))
) r
WHERE r.nth <= sqlc.arg(per_chat)::bigint
ORDER BY r.id
LIMIT sqlc.arg(row_limit)::integer;

-- name: DeleteBuyerMessage :exec
DELETE FROM telegram_buyer_messages WHERE id = @id;

-- name: SetBuyerMessageWait :one
-- Not tried again before not_before; counted (add 1) when it says something
-- about this message. Returns the count so far.
UPDATE telegram_buyer_messages
SET not_before = @not_before, attempts = attempts + sqlc.arg(add)::integer, error = @error, sending_at = NULL, updated_at = @now
WHERE id = @id
RETURNING attempts;

-- name: RetireBuyerMessagesOfUser :exec
-- A chat linked to the account: what the bot showed before starts afresh, so
-- those messages turn neutral and the new link only hears what comes next.
UPDATE telegram_buyer_messages SET user_id = NULL, updated_at = @now WHERE user_id = @user_id;

-- name: DeleteAllBuyerMessages :exec
-- Another bot: it can't edit the old one's messages.
DELETE FROM telegram_buyer_messages;

-- name: DeleteAllPendingAnswers :exec
DELETE FROM telegram_pending_answers;

-- name: DeletePendingAnswersOfLink :exec
-- A new link ends a pending own answer of the chat and of the account.
DELETE FROM telegram_pending_answers WHERE chat_id = @chat_id OR user_id = @user_id;

-- name: DropStalePendingAnswers :execrows
-- Pending answers that ran out, whose question closed, whose account was
-- deleted, or whose chat is no longer the account's.
DELETE FROM telegram_pending_answers p
WHERE p.expires_at <= sqlc.arg(now)::timestamptz
  OR NOT EXISTS (SELECT FROM approvals a WHERE a.id = p.approval_id AND a.status = 'open')
  OR EXISTS (SELECT FROM users u WHERE u.id = p.user_id AND u.deleted_at IS NOT NULL)
  OR NOT EXISTS (SELECT FROM telegram_chats c WHERE c.user_id = p.user_id AND c.chat_id = p.chat_id);

-- name: NewBuyerQuestions :many
-- Open questions of accounts that may use the buyer, with a linked chat that
-- can be sent to, not shown in that chat yet; the oldest few per chat.
SELECT approval_id, negotiation_id, user_id, chat_id FROM (
  SELECT a.id AS approval_id, a.negotiation_id, n.user_id, c.chat_id, a.created_at,
    row_number() OVER (PARTITION BY c.chat_id ORDER BY a.created_at, a.id) AS nth
  FROM approvals a
  JOIN negotiations n ON n.id = a.negotiation_id
  JOIN users u ON u.id = n.user_id
  JOIN telegram_chats c ON c.user_id = n.user_id
  WHERE a.status = 'open' AND a.expires_at > sqlc.arg(now)::timestamptz AND n.texts_cleared_at IS NULL
    AND u.role = 'admin' AND u.blocked_at IS NULL AND u.deleted_at IS NULL
    AND c.blocked_at IS NULL AND (c.retry_at IS NULL OR c.retry_at <= sqlc.arg(now)::timestamptz)
    AND NOT EXISTS (SELECT FROM telegram_buyer_messages m WHERE m.approval_id = a.id AND m.chat_id = c.chat_id AND m.user_id IS NOT NULL)
) r
WHERE r.nth <= sqlc.arg(per_chat)::bigint
ORDER BY r.created_at, r.approval_id
LIMIT sqlc.arg(row_limit)::integer;

-- name: InsertBuyerMessage :one
-- A row for a message, or the one there already is.
WITH added AS (
  INSERT INTO telegram_buyer_messages (negotiation_id, approval_id, kind, user_id, chat_id, event_seq, shown_seq, from_seq, created_at, updated_at)
  VALUES (@negotiation_id, sqlc.narg(approval_id), @kind, @user_id, @chat_id, sqlc.narg(event_seq), @shown_seq, @from_seq, @now, @now)
  ON CONFLICT DO NOTHING
  RETURNING id
)
SELECT id FROM added
UNION ALL
SELECT m.id FROM telegram_buyer_messages m
WHERE NOT EXISTS (SELECT FROM added) AND m.chat_id = @chat_id AND m.kind = @kind AND m.user_id IS NOT NULL
  AND (m.approval_id = sqlc.narg(approval_id) OR @kind <> 'question' AND m.negotiation_id = @negotiation_id
    AND m.event_seq IS NOT DISTINCT FROM sqlc.narg(event_seq))
LIMIT 1;

-- name: BuyerQuestionsToUpdate :many
-- Question messages whose question's state differs from what they show, in
-- chats that can be sent to, a few per chat. wanted is the state to show:
-- "paused" for a question the pause closed (its paused event has the same
-- time). Only messages that still ask are looked at: a closed one keeps what
-- it shows. One never sent and still asking is tried until Telegram refused
-- it max_attempts times.
SELECT id, approval_id, user_id, chat_id, message_id, shown, attempts, sending_at, wanted FROM (
  SELECT q.id, q.approval_id, q.user_id, q.chat_id, q.message_id, q.shown, q.attempts, q.sending_at, q.wanted,
    row_number() OVER (PARTITION BY q.chat_id ORDER BY q.id) AS nth
  FROM (
    SELECT m.id, m.approval_id, m.user_id, m.chat_id, m.message_id, m.shown, m.attempts, m.sending_at,
      (CASE
        WHEN a.status = 'open' AND a.expires_at <= sqlc.arg(now)::timestamptz THEN 'expired'
        WHEN a.status = 'open' AND EXISTS (SELECT FROM telegram_pending_answers p
          WHERE p.approval_id = a.id AND p.chat_id = m.chat_id AND p.expires_at > sqlc.arg(now)::timestamptz) THEN 'waiting'
        WHEN a.status = 'open' THEN 'open'
        WHEN a.status = 'answered' THEN 'answered:' || a.answer || ':' || a.answered_via
        WHEN a.status = 'cancelled' AND EXISTS (SELECT FROM negotiation_events e
          WHERE e.negotiation_id = a.negotiation_id AND e.kind = 'paused' AND e.at = a.closed_at) THEN 'paused'
        ELSE a.status
      END)::text AS wanted
    FROM telegram_buyer_messages m
    JOIN approvals a ON a.id = m.approval_id
    JOIN negotiations n ON n.id = m.negotiation_id
    JOIN users u ON u.id = m.user_id
    JOIN telegram_chats c ON c.user_id = m.user_id AND c.chat_id = m.chat_id
    WHERE m.kind = 'question' AND m.shown IN ('', 'open', 'waiting') AND n.texts_cleared_at IS NULL AND u.deleted_at IS NULL
      AND c.blocked_at IS NULL AND (c.retry_at IS NULL OR c.retry_at <= sqlc.arg(now)::timestamptz)
  ) q
  WHERE q.wanted <> q.shown AND (q.message_id IS NOT NULL OR q.wanted NOT IN ('open', 'waiting') OR q.attempts < sqlc.arg(max_attempts)::integer)
) r
WHERE r.nth <= sqlc.arg(per_chat)::bigint
ORDER BY r.id
LIMIT sqlc.arg(row_limit)::integer;

-- name: BuyerStatusToUpdate :many
-- Negotiations with events the account's chat hasn't taken in, a few per
-- chat. A chat without a status message for a negotiation starts at the last
-- event before it was linked (shown_seq and from_seq), so it never gets what
-- happened before; a negotiation that ended before then is left out. quiet:
-- the chat blocks the bot, or the account can't use the buyer now; the news
-- is taken in without a message, so nothing of that time comes later.
SELECT negotiation_id, user_id, chat_id, row_id, message_id, sending_at, event_seq, shown_seq, from_seq, quiet, dry_run,
  linked_at, started_after_link, place_blanked, pickup_blanked_at, chat_blocked FROM (
  SELECT n.id AS negotiation_id, n.user_id, c.chat_id, m.id AS row_id, m.message_id, m.sending_at, n.event_seq, n.dry_run,
    c.linked_at, (n.created_at >= c.linked_at)::boolean AS started_after_link,
    -- The pickup's place was blanked since the message was last drawn (#101):
    -- place_drawn_at is the blanking it was drawn after, as read before it was.
    coalesce(m.message_id IS NOT NULL AND n.pickup_blanked_at IS DISTINCT FROM m.place_drawn_at AND n.pickup_blanked_at IS NOT NULL, false)::boolean AS place_blanked,
    n.pickup_blanked_at, (c.blocked_at IS NOT NULL)::boolean AS chat_blocked,
    coalesce(m.shown_seq, (SELECT max(e.seq) FROM negotiation_events e WHERE e.negotiation_id = n.id AND e.at < c.linked_at), 0)::bigint AS shown_seq,
    coalesce(m.from_seq, (SELECT max(e.seq) FROM negotiation_events e WHERE e.negotiation_id = n.id AND e.at < c.linked_at), 0)::bigint AS from_seq,
    (c.blocked_at IS NOT NULL OR u.role <> 'admin' OR u.blocked_at IS NOT NULL)::boolean AS quiet,
    row_number() OVER (PARTITION BY c.chat_id ORDER BY n.id) AS nth
  FROM negotiations n
  JOIN users u ON u.id = n.user_id
  JOIN telegram_chats c ON c.user_id = n.user_id
  LEFT JOIN telegram_buyer_messages m ON m.negotiation_id = n.id AND m.kind = 'status' AND m.chat_id = c.chat_id AND m.user_id = n.user_id
  WHERE (c.retry_at IS NULL OR c.retry_at <= sqlc.arg(now)::timestamptz)
    AND u.deleted_at IS NULL AND n.texts_cleared_at IS NULL
    AND (m.id IS NOT NULL AND n.event_seq > m.shown_seq
      -- Not in a chat that blocks the bot: it can't be edited there.
      OR m.id IS NOT NULL AND m.message_id IS NOT NULL AND n.pickup_blanked_at IS NOT NULL
        AND n.pickup_blanked_at IS DISTINCT FROM m.place_drawn_at AND c.blocked_at IS NULL
      -- A dry run's step can decide without an event (#79): what it would
      -- have sent shows too.
      OR m.id IS NOT NULL AND n.dry_run AND n.finished_at IS NULL AND EXISTS (SELECT FROM buyer_actions a
        WHERE a.negotiation_id = n.id AND a.status = 'dry_run' AND a.created_at > m.updated_at)
      OR m.id IS NULL AND (n.finished_at IS NULL OR n.finished_at >= c.linked_at))
) r
WHERE r.nth <= sqlc.arg(per_chat)::bigint
ORDER BY r.negotiation_id
LIMIT sqlc.arg(row_limit)::integer;

-- name: NotableEvents :many
-- The newest events a status message lists, after from and up to up_to,
-- newest first.
SELECT * FROM negotiation_events e
WHERE e.negotiation_id = @negotiation_id AND e.seq > sqlc.arg(after)::bigint AND e.seq <= sqlc.arg(up_to)::bigint
  AND (e.kind IN ('bid_out', 'bid_in', 'message_out', 'idle', 'pickup', 'pickup_cleared', 'pickup_reminder', 'pickup_check', 'pickup_failed')
    OR e.kind = 'state' AND e.state_to IN ('agreed', 'ordered', 'paid', 'done', 'lost', 'cancelled', 'stopped'))
ORDER BY e.seq DESC
LIMIT sqlc.arg(row_limit)::integer;

-- name: AttentionEvents :many
-- The idle notices, the pickup with its reminder and "Gelukt?" (#81), and
-- the ends after a status message's last news, up to up_to: each gets a
-- message of its own (attention in internal/monitor/buyer_text.go).
SELECT * FROM negotiation_events e
WHERE e.negotiation_id = @negotiation_id AND e.seq > sqlc.arg(after)::bigint AND e.seq <= sqlc.arg(up_to)::bigint
  AND (e.kind IN ('idle', 'pickup', 'pickup_reminder', 'pickup_check') OR e.kind = 'state' AND e.state_to IN ('done', 'lost', 'cancelled', 'stopped'))
ORDER BY e.seq;

-- name: DeleteUnsentNotices :exec
-- A chat that took news in quietly: what it didn't get then never comes.
DELETE FROM telegram_buyer_messages
WHERE negotiation_id = @negotiation_id AND chat_id = @chat_id AND kind = 'notice' AND message_id IS NULL;

-- name: BuyerNoticesToSend :many
-- Notices of their own not sent yet, in chats that can be sent to, a few per
-- chat.
SELECT id, negotiation_id, user_id, chat_id, event_seq, sending_at FROM (
  SELECT m.id, m.negotiation_id, m.user_id, m.chat_id, m.event_seq, m.sending_at,
    row_number() OVER (PARTITION BY m.chat_id ORDER BY m.id) AS nth
  FROM telegram_buyer_messages m
  JOIN negotiations n ON n.id = m.negotiation_id
  JOIN users u ON u.id = m.user_id
  JOIN telegram_chats c ON c.user_id = m.user_id AND c.chat_id = m.chat_id
  WHERE m.kind = 'notice' AND m.shown = '' AND m.attempts < sqlc.arg(max_attempts)::integer
    AND n.texts_cleared_at IS NULL AND u.deleted_at IS NULL
    AND c.blocked_at IS NULL AND (c.retry_at IS NULL OR c.retry_at <= sqlc.arg(now)::timestamptz)
) r
WHERE r.nth <= sqlc.arg(per_chat)::bigint
ORDER BY r.id
LIMIT sqlc.arg(row_limit)::integer;

-- name: NegotiationEventAt :one
SELECT * FROM negotiation_events WHERE negotiation_id = @negotiation_id AND seq = @seq;

-- name: QuestionView :one
-- What a question's message shows: the question, its negotiation, the
-- product, and the seller's last words before it was asked.
SELECT a.*, n.title, n.url, n.asking_cents, n.agreed_cents, n.rules, n.dry_run, w.query AS product,
  coalesce((SELECT e.body FROM negotiation_events e WHERE e.negotiation_id = n.id AND e.seq <= a.seen_seq
    AND e.kind IN ('message_in', 'bid_in') AND e.actor = 'seller' ORDER BY e.seq DESC LIMIT 1), '')::text AS seller_said,
  (SELECT e.amount_cents FROM negotiation_events e WHERE e.negotiation_id = n.id AND e.seq <= a.seen_seq
    AND e.kind = 'bid_in' ORDER BY e.seq DESC LIMIT 1) AS seller_bid_cents
FROM approvals a JOIN negotiations n ON n.id = a.negotiation_id JOIN watches w ON w.id = n.watch_id
WHERE a.id = @id;

-- name: StatusView :one
SELECT n.*, w.query AS product FROM negotiations n JOIN watches w ON w.id = n.watch_id WHERE n.id = @id;

-- name: SetBuyerMessageSending :exec
-- A first send starts: found still set later, it was interrupted.
UPDATE telegram_buyer_messages SET sending_at = @now, updated_at = @now WHERE id = @id;

-- name: SetBuyerMessageSent :exec
UPDATE telegram_buyer_messages SET message_id = @message_id, shown = @shown, shown_seq = @shown_seq,
  attempts = 0, error = '', sending_at = NULL, updated_at = @now, place_drawn_at = sqlc.narg(place_drawn_at)::timestamptz
WHERE id = @id;

-- name: SetBuyerStatusDrawn :exec
-- A status message edited to what it should show, after the pickup's
-- blanking it read before (#101).
UPDATE telegram_buyer_messages SET shown = @shown, shown_seq = @shown_seq, attempts = 0, error = '', sending_at = NULL,
  updated_at = @now, place_drawn_at = sqlc.narg(place_drawn_at)::timestamptz
WHERE id = @id;

-- name: SetBuyerMessageShown :exec
UPDATE telegram_buyer_messages SET shown = @shown, shown_seq = @shown_seq, attempts = 0, error = '', sending_at = NULL, updated_at = @now
WHERE id = @id;

-- name: SetBuyerMessageGone :exec
-- Telegram can't find the message any more: it is sent again as a new one.
UPDATE telegram_buyer_messages SET message_id = NULL, shown = '', sending_at = NULL, updated_at = @now WHERE id = @id;

-- name: SetBuyerMessageFailed :one
-- A refusal about this message alone: after a few, it shows what it should
-- without being sent, so it doesn't come back every round. Returns the
-- refusals so far.
UPDATE telegram_buyer_messages
SET attempts = attempts + 1, error = @error, sending_at = NULL, updated_at = @now,
  shown = CASE WHEN attempts + 1 >= sqlc.arg(max_attempts)::integer THEN @shown ELSE shown END,
  shown_seq = CASE WHEN attempts + 1 >= sqlc.arg(max_attempts)::integer THEN @shown_seq ELSE shown_seq END,
  -- Given up: not drawn again for a blanked place either (#101).
  place_drawn_at = CASE WHEN attempts + 1 >= sqlc.arg(max_attempts)::integer
    THEN (SELECT n.pickup_blanked_at FROM negotiations n WHERE n.id = telegram_buyer_messages.negotiation_id) ELSE place_drawn_at END
WHERE telegram_buyer_messages.id = @id
RETURNING attempts;

-- name: ClearBuyerMessageSending :exec
-- A send Telegram answered with a wait or that never reached it: no outcome
-- to keep, and nothing was sent.
UPDATE telegram_buyer_messages SET sending_at = NULL, updated_at = @now WHERE id = @id;

-- name: SavePendingAnswer :exec
-- Zelf antwoorden: one per chat, a new press replaces the last.
INSERT INTO telegram_pending_answers (chat_id, user_id, approval_id, created_at, expires_at)
VALUES (@chat_id, @user_id, @approval_id, @now, @expires_at)
ON CONFLICT (chat_id) DO UPDATE SET user_id = excluded.user_id, approval_id = excluded.approval_id,
  prompt_message_id = NULL, created_at = excluded.created_at, expires_at = excluded.expires_at;

-- name: SetPendingPrompt :exec
UPDATE telegram_pending_answers SET prompt_message_id = @prompt_message_id WHERE chat_id = @chat_id AND approval_id = @approval_id;

-- name: PendingAnswer :one
-- A chat's pending answer, while it runs and the chat is still its account's.
SELECT p.* FROM telegram_pending_answers p
JOIN telegram_chats c ON c.chat_id = p.chat_id AND c.user_id = p.user_id
WHERE p.chat_id = @chat_id AND p.expires_at > sqlc.arg(now)::timestamptz;

-- name: DeletePendingAnswer :execrows
DELETE FROM telegram_pending_answers WHERE chat_id = @chat_id;

-- name: DeletePendingAnswerFor :execrows
DELETE FROM telegram_pending_answers WHERE chat_id = @chat_id AND approval_id = @approval_id;

-- name: AlertToStart :one
-- An alert of the account's own product, not archived, while the watch still
-- has its listing (#79, Laat de AI bieden). Nothing for another account's.
SELECT a.watch_id, a.item_id FROM alerts a
JOIN watches w ON w.id = a.watch_id
JOIN watch_listings l ON l.watch_id = a.watch_id AND l.item_id = a.item_id
WHERE a.id = @id AND w.user_id = sqlc.arg(user_id)::uuid AND w.archived_at IS NULL;

-- name: WatchListingView :one
-- The listing as the watch saw it last (pruning removes it): the price the
-- alert showed.
SELECT price_cents, price_type FROM watch_listings WHERE watch_id = @watch_id AND item_id = @item_id;

-- name: WatchBuyerAccount :one
-- The owner of a product that isn't archived, and whether that account may
-- use the AI buyer now (#79: the alert's Laat de AI bieden button).
SELECT u.id AS user_id, (u.role = 'admin' AND u.blocked_at IS NULL AND u.deleted_at IS NULL)::boolean AS allowed
FROM watches w JOIN users u ON u.id = w.user_id
WHERE w.id = @id AND w.archived_at IS NULL;

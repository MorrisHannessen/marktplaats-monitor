-- The AI buyer's negotiations (#77); see internal/store/negotiations.go.

-- name: StartNegotiation :one
-- A new negotiation, unless the account has an open one for this listing.
INSERT INTO negotiations (user_id, watch_id, item_id, seller_id, title, url, asking_cents, usual_cents, price_type, rules, dry_run, wake_at, last_event_at, created_at, updated_at)
VALUES (@user_id, @watch_id, @item_id, sqlc.narg(seller_id), @title, @url, sqlc.narg(asking_cents), sqlc.narg(usual_cents), @price_type, @rules, @dry_run,
  sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz)
ON CONFLICT (user_id, item_id) WHERE finished_at IS NULL DO NOTHING
RETURNING *;

-- name: OpenNegotiationOf :one
SELECT * FROM negotiations WHERE user_id = @user_id AND item_id = @item_id AND finished_at IS NULL;

-- name: LockSeller :exec
-- Starting a negotiation with a seller and forget-seller take turns per
-- seller, so a start can't slip in after forget-seller deleted.
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(seller_id)::bigint::text, 7766007701));

-- name: OwnWatch :one
-- Whether the account has this product, not archived.
SELECT EXISTS (SELECT FROM watches WHERE id = @id AND user_id = sqlc.arg(user_id)::uuid AND archived_at IS NULL)::boolean;

-- name: LockNegotiation :one
SELECT * FROM negotiations WHERE id = @id FOR UPDATE;

-- name: LockNegotiationOf :one
-- The account's own negotiation, locked.
SELECT * FROM negotiations WHERE id = @id AND user_id = @user_id FOR UPDATE;

-- name: NegotiationOf :one
-- pickup_failed: the user said Niet gelukt to the pickup that holds now (#144).
SELECT n.*, w.query AS product,
  EXISTS (SELECT 1 FROM negotiation_events f WHERE f.negotiation_id = n.id AND f.kind = 'pickup_failed'
    AND f.seq > (SELECT coalesce(max(p.seq), 0) FROM negotiation_events p WHERE p.negotiation_id = n.id AND p.kind IN ('pickup', 'pickup_cleared'))
  )::boolean AS pickup_failed
FROM negotiations n JOIN watches w ON w.id = n.watch_id
WHERE n.id = @id AND n.user_id = @user_id;

-- name: ListNegotiations :many
-- An account's negotiations, open or finished, newest first, before a cursor;
-- with waiting, only the open ones that wait for the user's answer; with
-- pickups, only the open ones with a planned pickup the user hasn't said
-- Niet gelukt to (#144), also while a question waits; no dry runs; the
-- first pickup first, one page.
SELECT n.*, w.query AS product,
  EXISTS (SELECT 1 FROM negotiation_events f WHERE f.negotiation_id = n.id AND f.kind = 'pickup_failed'
    AND f.seq > (SELECT coalesce(max(p.seq), 0) FROM negotiation_events p WHERE p.negotiation_id = n.id AND p.kind IN ('pickup', 'pickup_cleared'))
  )::boolean AS pickup_failed
FROM negotiations n JOIN watches w ON w.id = n.watch_id
WHERE n.user_id = @user_id
  AND (n.finished_at IS NOT NULL) = sqlc.arg(finished)::boolean
  AND (NOT sqlc.arg(waiting)::boolean OR n.state = 'waiting_for_you' AND EXISTS (
    SELECT 1 FROM approvals a WHERE a.negotiation_id = n.id AND a.status = 'open' AND a.expires_at > sqlc.arg(now)::timestamptz))
  AND (NOT sqlc.arg(pickups)::boolean OR n.pickup_at IS NOT NULL AND NOT n.dry_run
    AND (n.state = 'pickup_planned' OR n.state = 'waiting_for_you' AND n.resume_state = 'pickup_planned')
    AND NOT EXISTS (SELECT 1 FROM negotiation_events f WHERE f.negotiation_id = n.id AND f.kind = 'pickup_failed'
      AND f.seq > (SELECT coalesce(max(p.seq), 0) FROM negotiation_events p WHERE p.negotiation_id = n.id AND p.kind IN ('pickup', 'pickup_cleared'))))
  AND (sqlc.narg(before)::uuid IS NULL OR n.id < sqlc.narg(before)::uuid)
ORDER BY CASE WHEN sqlc.arg(pickups)::boolean THEN n.pickup_at END ASC, n.id DESC
LIMIT sqlc.arg(row_limit)::integer;

-- name: NextEventSeq :one
-- The number of a new event; the caller holds the negotiation's row.
UPDATE negotiations SET event_seq = event_seq + 1, last_event_at = @at, updated_at = @at
WHERE id = @id
RETURNING event_seq;

-- name: TouchNegotiation :exec
-- Something happened that isn't an event yet (the user queued a message or a
-- bid): the idle periods start again.
UPDATE negotiations SET last_event_at = @at, updated_at = @at WHERE id = @id;

-- name: NextQuietEventSeq :one
-- The number of an event that isn't something happening (the idle notice):
-- last_event_at stays.
UPDATE negotiations SET event_seq = event_seq + 1, idle_noticed_at = @at, updated_at = @at
WHERE id = @id
RETURNING event_seq;

-- name: NextActionSeq :one
-- The place of a new action in its negotiation's queue; the caller holds the
-- negotiation's row.
UPDATE negotiations SET action_seq = action_seq + 1 WHERE id = @id RETURNING action_seq;

-- name: ClockAfterLock :one
-- The database's time now, not the transaction's start: after waiting for a
-- lock, deadlines are checked against this.
SELECT clock_timestamp()::timestamptz;

-- name: InsertEvent :one
INSERT INTO negotiation_events (negotiation_id, seq, at, kind, actor, body, amount_cents, state_from, state_to, approval_id, reason, data, external_id)
VALUES (@negotiation_id, @seq, @at, @kind, @actor, @body, sqlc.narg(amount_cents), sqlc.narg(state_from), sqlc.narg(state_to),
  sqlc.narg(approval_id), @reason, sqlc.narg(data), sqlc.narg(external_id))
RETURNING *;

-- name: EventWithExternalID :one
SELECT EXISTS (SELECT FROM negotiation_events WHERE negotiation_id = @negotiation_id AND external_id = @external_id)::boolean;

-- name: WroteAfter :one
-- Whether the seller or the user added something after event seq, or a send
-- failed.
SELECT EXISTS (SELECT FROM negotiation_events
  WHERE negotiation_id = @negotiation_id AND seq > @seq AND (actor IN ('seller', 'user') OR kind = 'action_failed'))::boolean;

-- name: NegotiationEvents :many
SELECT * FROM negotiation_events WHERE negotiation_id = @negotiation_id ORDER BY seq;

-- name: LastEvents :many
-- The last event of each of these negotiations.
SELECT DISTINCT ON (negotiation_id) * FROM negotiation_events
WHERE negotiation_id = ANY(@ids::uuid[])
ORDER BY negotiation_id, seq DESC;

-- name: SetNegotiationState :exec
UPDATE negotiations
SET state = @state, resume_state = sqlc.narg(resume_state), agreed_cents = sqlc.narg(agreed_cents),
    finished_at = sqlc.narg(finished_at), updated_at = @now,
    wake_at = CASE WHEN sqlc.narg(finished_at)::timestamptz IS NULL THEN wake_at END
WHERE id = @id;

-- name: WakeNegotiation :exec
-- Something new: the agent looks at it at the latest at, or sooner if it was
-- due sooner already.
UPDATE negotiations SET wake_at = LEAST(wake_at, sqlc.arg(at)::timestamptz), updated_at = @now
WHERE id = @id AND finished_at IS NULL;

-- name: SetNegotiationControl :exec
-- Pause, resume, take over and hand back.
UPDATE negotiations SET paused_at = sqlc.narg(paused_at), driver = @driver, updated_at = @now WHERE id = @id;

-- name: SetNegotiationRules :execrows
-- New rules, when they differ from the ones it runs with.
UPDATE negotiations SET rules = @rules, updated_at = @now WHERE id = @id AND rules IS DISTINCT FROM @rules::jsonb;

-- name: PickNegotiation :one
-- The negotiation a worker takes next: due, or claimed by a worker whose
-- lease ran out before it let go and before its step committed (a crash:
-- the step is taken again; one that committed waits for its wake-up); open,
-- not paused, driven by the AI, not claimed, without a question that still
-- runs, of an account the buyer is on for (buyer_on, #83). Locked until
-- the claim's transaction ends.
SELECT n.id FROM negotiations n
WHERE n.finished_at IS NULL AND n.paused_at IS NULL AND n.driver = 'ai'
  AND (n.wake_at <= sqlc.arg(now)::timestamptz
    OR n.locked_until <= sqlc.arg(now)::timestamptz AND n.step_claim IS DISTINCT FROM n.claim_id)
  AND (n.locked_until IS NULL OR n.locked_until <= sqlc.arg(now)::timestamptz)
  AND EXISTS (SELECT FROM buyer_on o WHERE o.user_id = n.user_id)
  AND NOT EXISTS (SELECT FROM approvals a WHERE a.negotiation_id = n.id AND a.status = 'open' AND a.expires_at > sqlc.arg(now)::timestamptz)
ORDER BY coalesce(n.wake_at, n.locked_until), n.id
LIMIT 1
FOR UPDATE OF n SKIP LOCKED;

-- name: ClaimNegotiation :one
UPDATE negotiations
SET claim_id = uuidv7(), locked_by = sqlc.arg(worker)::text, locked_until = sqlc.arg(locked_until)::timestamptz, wake_at = NULL, updated_at = @now
WHERE id = @id
RETURNING *;

-- name: LockClaimedNegotiation :one
-- A negotiation with this claim, locked; the caller checks the rest with the
-- time after the lock.
SELECT * FROM negotiations WHERE id = @id AND claim_id = sqlc.arg(claim_id)::uuid FOR UPDATE;

-- name: ReleaseNegotiation :execrows
-- Lets a claim go. wake_at is the earlier of the agent's timer and whatever
-- woke it during the claim.
UPDATE negotiations
SET claim_id = NULL, locked_by = NULL, locked_until = NULL, updated_at = @now,
    wake_at = CASE WHEN finished_at IS NULL THEN LEAST(wake_at, sqlc.narg(next)::timestamptz) END
WHERE id = @id AND claim_id = sqlc.arg(claim_id)::uuid;

-- name: MarkStepApplied :exec
UPDATE negotiations SET step_claim = sqlc.arg(claim_id)::uuid, updated_at = @now WHERE id = @id;

-- name: OpenApproval :one
SELECT * FROM approvals WHERE negotiation_id = @negotiation_id AND status = 'open';

-- name: OpenApprovals :many
SELECT * FROM approvals WHERE negotiation_id = ANY(@ids::uuid[]) AND status = 'open';

-- name: ApprovalOf :one
-- An approval, with its negotiation's account.
SELECT a.*, n.user_id FROM approvals a JOIN negotiations n ON n.id = a.negotiation_id WHERE a.id = @id;

-- name: InsertApproval :one
INSERT INTO approvals (negotiation_id, kind, spends_money, note, step, seen_seq, created_at, expires_at, scam)
VALUES (@negotiation_id, @kind, @spends_money, @note, @step, @seen_seq, @created_at, @expires_at, sqlc.narg(scam))
RETURNING *;

-- name: RecordListingBids :exec
-- The bids on a negotiation's listing as the inbox reader read them (#133).
UPDATE negotiations SET bids_read_at = sqlc.arg(now)::timestamptz, bids_highest_cents = @highest_cents,
  bids_count = @bids, bids_ours_cents = @ours_cents
WHERE id = @id AND finished_at IS NULL;

-- name: ListingNow :one
-- What the app knows of a negotiation's listing now (#133): the watch's view
-- of it, when the watch still has it and its product isn't archived, and the
-- bids the inbox reader read last. watch_known false: gone.
SELECT n.watch_id, n.item_id, n.price_type AS negotiation_price_type,
  (l.item_id IS NOT NULL AND w.archived_at IS NULL)::boolean AS watch_known,
  l.last_seen_at, l.price_cents, coalesce(l.price_type, '')::text AS price_type,
  n.bids_read_at, n.bids_highest_cents, n.bids_count, n.bids_ours_cents,
  (SELECT a.amount_cents FROM buyer_actions a WHERE a.negotiation_id = n.id AND a.kind = 'bid' AND a.status IN ('sent', 'dry_run')
    ORDER BY a.seq DESC LIMIT 1) AS last_bid_cents
FROM negotiations n
JOIN watches w ON w.id = n.watch_id
LEFT JOIN watch_listings l ON l.watch_id = n.watch_id AND l.item_id = n.item_id
WHERE n.id = @id;

-- name: CloseApproval :exec
UPDATE approvals SET status = @status, closed_at = sqlc.arg(now)::timestamptz WHERE id = @id AND status = 'open';

-- name: AnswerApproval :one
-- The first answer, while the question is open and runs.
UPDATE approvals
SET status = 'answered', closed_at = sqlc.arg(now)::timestamptz, answer = sqlc.arg(answer)::text, answer_text = @answer_text,
    answered_by = sqlc.arg(answered_by)::uuid, answered_via = sqlc.arg(answered_via)::text, answered_from = @answered_from
WHERE id = @id AND status = 'open' AND expires_at > sqlc.arg(now)::timestamptz
RETURNING *;

-- name: InsertBuyerAction :execrows
INSERT INTO buyer_actions (negotiation_id, user_id, send_key, step_id, position, seq, kind, body, amount_cents, made_by, status, created_at, finished_at)
VALUES (@negotiation_id, @user_id, @send_key, @step_id, @position, @seq, @kind, @body, sqlc.narg(amount_cents), @made_by, @status, @now,
  CASE WHEN @status::text = 'dry_run' THEN @now::timestamptz END)
ON CONFLICT (send_key) DO NOTHING;

-- name: CancelPendingActions :execrows
-- Cancels a negotiation's unsent actions, only the AI's with ai_only.
UPDATE buyer_actions SET status = 'cancelled', finished_at = sqlc.arg(now)::timestamptz
WHERE negotiation_id = @negotiation_id AND status = 'pending' AND (NOT sqlc.arg(ai_only)::boolean OR made_by = 'ai');

-- name: CancelStepActions :execrows
UPDATE buyer_actions SET status = 'cancelled', finished_at = sqlc.arg(now)::timestamptz
WHERE negotiation_id = @negotiation_id AND step_id = @step_id AND status = 'pending';

-- name: PickBuyerAction :one
-- The action a sender takes next: pending, or sending under a lease that ran
-- out; the first unsent one of its negotiation; its negotiation open and not
-- paused, and driven by the AI for the AI's actions; its account on for the
-- buyer (buyer_on, #83), with nothing else sending (also one
-- whose lease ran out: StaleBuyerActions ends those that can't be sent again).
-- Its account's Marktplaats session isn't stopped (#75: no row is no session
-- yet, which the sender finds out), its last action finished before
-- gap_since, fewer than day_cap actions finished after day_since, and of a
-- message or bid fewer than message_cap or bid_cap of that kind (#83). An
-- action that failed before it reached Marktplaats (expired, stopped, cap)
-- counts for none of these. One handed back waits for its retry_at.
SELECT a.id, a.status, a.user_id FROM buyer_actions a
JOIN negotiations n ON n.id = a.negotiation_id
WHERE (a.status = 'pending' OR a.status = 'sending' AND a.locked_until <= sqlc.arg(now)::timestamptz)
  AND n.finished_at IS NULL AND n.paused_at IS NULL AND NOT n.dry_run
  AND (a.made_by = 'user' OR n.driver = 'ai')
  AND EXISTS (SELECT FROM buyer_on o WHERE o.user_id = a.user_id)
  AND NOT (a.user_id = ANY(sqlc.arg(skip_users)::uuid[]))
  AND (a.retry_at IS NULL OR a.retry_at <= sqlc.arg(now)::timestamptz)
  AND NOT EXISTS (SELECT FROM marktplaats_sessions m WHERE m.user_id = a.user_id AND m.status <> 'ok')
  AND NOT EXISTS (SELECT FROM buyer_actions g WHERE g.user_id = a.user_id AND g.finished_at > sqlc.arg(gap_since)::timestamptz
    AND (g.status = 'sent' OR g.status = 'failed' AND g.error NOT IN ('expired', 'stopped', 'cap')))
  AND (SELECT count(*) FROM buyer_actions c WHERE c.user_id = a.user_id AND c.finished_at > sqlc.arg(day_since)::timestamptz
    AND (c.status = 'sent' OR c.status = 'failed' AND c.error NOT IN ('expired', 'stopped', 'cap'))) < sqlc.arg(day_cap)::bigint
  AND (a.kind NOT IN ('message', 'bid') OR (SELECT count(*) FROM buyer_actions k WHERE k.user_id = a.user_id AND k.kind = a.kind
    AND k.finished_at > sqlc.arg(day_since)::timestamptz AND (k.status = 'sent' OR k.status = 'failed' AND k.error NOT IN ('expired', 'stopped', 'cap')))
    < CASE a.kind WHEN 'message' THEN sqlc.arg(message_cap)::bigint ELSE sqlc.arg(bid_cap)::bigint END)
  AND NOT EXISTS (SELECT FROM buyer_actions b WHERE b.user_id = a.user_id AND b.id <> a.id AND b.status = 'sending')
  AND NOT EXISTS (SELECT FROM buyer_actions e
    WHERE e.negotiation_id = a.negotiation_id AND e.status IN ('pending', 'sending') AND e.seq < a.seq)
ORDER BY (a.status = 'sending') DESC, a.created_at, a.negotiation_id, a.seq
LIMIT 1
FOR UPDATE OF a SKIP LOCKED;

-- name: StaleBuyerActions :many
-- Actions whose sender's lease ran out while sending, on a negotiation that
-- can't send them any more: ended, paused, a dry run, or taken over for an AI
-- action. Whether they went out is unknown; they end as failed.
SELECT a.id, a.negotiation_id FROM buyer_actions a JOIN negotiations n ON n.id = a.negotiation_id
WHERE a.status = 'sending' AND a.locked_until <= sqlc.arg(now)::timestamptz
  AND (n.finished_at IS NOT NULL OR n.paused_at IS NOT NULL OR n.dry_run OR a.made_by = 'ai' AND n.driver = 'user')
ORDER BY a.locked_until
LIMIT 100;

-- name: LockStaleBuyerAction :one
SELECT * FROM buyer_actions WHERE id = @id AND status = 'sending' AND locked_until <= sqlc.arg(now)::timestamptz FOR UPDATE;

-- name: ClaimBuyerAction :one
UPDATE buyer_actions
SET status = 'sending', claim_id = uuidv7(), locked_by = sqlc.arg(worker)::text, locked_until = sqlc.arg(locked_until)::timestamptz, attempts = attempts + 1
WHERE id = @id
RETURNING *;

-- name: NegotiationActions :many
SELECT * FROM buyer_actions WHERE negotiation_id = @negotiation_id ORDER BY seq;

-- name: NegotiationChat :one
SELECT item_id, conversation_id FROM negotiations WHERE id = @id;

-- name: ReleaseBuyerAction :execrows
-- Hands a claimed action back unsent (#75: its session stopped, or a read
-- before it failed), so a claim from retry_at on sends it as if new. A
-- counted release (an error, not a stop) adds to releases. One that a stop or
-- a pause would have cancelled while it was claimed (#83) is cancelled now,
-- as CancelPendingActions does: a resume never sends it.
UPDATE buyer_actions a SET status = CASE WHEN h.cancel THEN 'cancelled' ELSE 'pending' END,
  finished_at = CASE WHEN h.cancel THEN now() END,
  claim_id = NULL, locked_by = NULL, locked_until = NULL, attempts = greatest(attempts - 1, 0),
  retry_at = sqlc.arg(retry_at)::timestamptz, releases = releases + CASE WHEN sqlc.arg(counted)::boolean THEN 1 ELSE 0 END
FROM (SELECT b.id, (n.paused_at IS NOT NULL AND (b.made_by = 'ai' OR coalesce(n.pause_reason, 'user') <> 'user')
    OR NOT EXISTS (SELECT FROM buyer_on o WHERE o.user_id = b.user_id))::boolean AS cancel
  FROM buyer_actions b JOIN negotiations n ON n.id = b.negotiation_id WHERE b.id = @id) h
WHERE a.id = h.id AND a.claim_id = @claim_id AND a.status = 'sending';

-- name: ParkBuyerAction :execrows
-- Keeps a claimed action sending until until, as it is (#74: the session's
-- requests of the day ran out while it may have gone out): the claim that
-- parks it isn't counted, so the next claim reads it back as before.
UPDATE buyer_actions SET locked_until = sqlc.arg(until)::timestamptz, attempts = greatest(attempts - 1, 0)
WHERE id = @id AND claim_id = @claim_id AND status = 'sending';

-- name: SetNegotiationConversation :exec
UPDATE negotiations SET conversation_id = @conversation_id WHERE id = @id AND user_id = @user_id;

-- name: BuyerActionNegotiation :one
SELECT negotiation_id FROM buyer_actions WHERE id = @id;

-- name: LockClaimedBuyerAction :one
SELECT * FROM buyer_actions WHERE id = @id AND claim_id = sqlc.arg(claim_id)::uuid AND status = 'sending' FOR UPDATE;

-- name: FinishBuyerAction :exec
UPDATE buyer_actions
SET status = @status, claim_id = NULL, locked_by = NULL, locked_until = NULL, finished_at = sqlc.arg(now)::timestamptz,
    external_id = sqlc.narg(external_id), error = @error
WHERE id = @id;

-- name: OpenNegotiationsOfUser :many
SELECT id FROM negotiations WHERE user_id = @user_id AND finished_at IS NULL ORDER BY id;

-- name: IdleNegotiations :many
-- Open negotiations nothing happened in since before, that still need
-- something done: a stop, a notice not written yet since the last event,
-- or, for the notice states, the long stop.
SELECT id FROM negotiations
WHERE finished_at IS NULL AND last_event_at < @before
  AND (NOT (coalesce(resume_state, state) = ANY(sqlc.arg(notice_states)::text[]))
    OR idle_noticed_at IS NULL OR idle_noticed_at < last_event_at
    OR last_event_at < sqlc.arg(long_before)::timestamptz)
ORDER BY id LIMIT sqlc.arg(row_limit)::integer;

-- name: LockNegotiationsToClear :many
-- Finished before before, with texts not blanked yet: never blanked, or an
-- event came after the last time (a seller who writes after the end).
-- Locked, in order, before their events, questions and actions are touched,
-- as everywhere else.
SELECT id FROM negotiations
WHERE finished_at < sqlc.arg(before)::timestamptz AND (texts_cleared_seq IS NULL OR event_seq > texts_cleared_seq)
ORDER BY id LIMIT sqlc.arg(row_limit)::integer
FOR UPDATE;

-- name: ClearEventTexts :exec
UPDATE negotiation_events SET body = '', reason = '', data = NULL
WHERE negotiation_id = ANY(@ids::uuid[]) AND (body <> '' OR reason <> '' OR data IS NOT NULL);

-- name: ClearApprovalTexts :exec
UPDATE approvals SET note = '', step = '{}', answer_text = '', answered_from = '' WHERE negotiation_id = ANY(@ids::uuid[]);

-- name: ClearActionTexts :exec
UPDATE buyer_actions SET body = '', error = '' WHERE negotiation_id = ANY(@ids::uuid[]);

-- name: MarkTextsCleared :execrows
UPDATE negotiations SET texts_cleared_at = sqlc.arg(now)::timestamptz, texts_cleared_seq = event_seq,
  pickup_place = '', pickup_seller_name = '' WHERE id = ANY(@ids::uuid[]);

-- name: DeleteFinishedNegotiations :execrows
-- With their events, questions and actions.
DELETE FROM negotiations WHERE finished_at < sqlc.arg(before)::timestamptz;

-- name: ForgetNegotiations :execrows
-- A seller's objection: their negotiations, by seller and by listing.
DELETE FROM negotiations WHERE seller_id = sqlc.arg(seller_id)::bigint OR item_id = ANY(@item_ids::text[]);

-- name: IdleDryRuns :many
-- Open dry runs nothing happened in since before (#79): their seller never
-- answers, so they would hold the listing until NegotiationIdle. One that
-- waits on the user (a question that still asks, a pause) or on a wake to
-- come is left alone.
SELECT n.id FROM negotiations n
WHERE n.finished_at IS NULL AND n.dry_run AND n.last_event_at < @before
  AND n.paused_at IS NULL AND (n.wake_at IS NULL OR n.wake_at <= sqlc.arg(now)::timestamptz)
  AND NOT EXISTS (SELECT FROM approvals a WHERE a.negotiation_id = n.id AND a.status = 'open' AND a.expires_at > sqlc.arg(now)::timestamptz)
ORDER BY n.id LIMIT sqlc.arg(row_limit)::integer;

-- name: DryRunActions :many
-- What a dry run would have sent, the newest first: only what it decided
-- from after (the chat's link) on, so a chat never lists what came before.
SELECT a.* FROM buyer_actions a
WHERE a.negotiation_id = @negotiation_id AND a.status = 'dry_run' AND a.created_at >= sqlc.arg(after)::timestamptz
ORDER BY a.seq DESC LIMIT sqlc.arg(row_limit)::integer;

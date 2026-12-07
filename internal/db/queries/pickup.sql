-- The AI buyer's pickup (#81).

-- name: SetPickup :exec
-- A planned or moved pickup: the reminder and "Gelukt?" start again. The
-- same time and place confirmed again keep them.
UPDATE negotiations SET pickup_at = @pickup_at, pickup_place = @place, pickup_seller_name = @seller_name,
  pickup_reminded_at = CASE WHEN pickup_at = @pickup_at AND pickup_place = @place THEN pickup_reminded_at END,
  pickup_checks = CASE WHEN pickup_at = @pickup_at AND pickup_place = @place THEN pickup_checks ELSE 0 END,
  pickup_checked_at = CASE WHEN pickup_at = @pickup_at AND pickup_place = @place THEN pickup_checked_at END,
  pickup_distance_ok = pickup_distance_ok OR @distance_ok::boolean, pickup_step_id = @step_id, updated_at = @now
WHERE id = @id;

-- name: ClearPickup :exec
UPDATE negotiations SET pickup_at = NULL, pickup_place = '', pickup_seller_name = '',
  pickup_reminded_at = NULL, pickup_checks = 0, pickup_checked_at = NULL, pickup_step_id = '', updated_at = @now
WHERE id = @id;

-- name: PickupsDue :many
-- Pickups whose reminder or "Gelukt?" is due: the reminder from remind_from
-- until the pickup, the first "Gelukt?" from check_from, the next ones a day
-- after the last. A dry run has no real pickup.
SELECT id FROM negotiations
WHERE coalesce(CASE WHEN state = 'waiting_for_you' THEN resume_state END, state) = 'pickup_planned'
  AND pickup_at IS NOT NULL AND finished_at IS NULL AND NOT dry_run AND (
  (pickup_reminded_at IS NULL AND pickup_at <= @remind_until::timestamptz AND pickup_at > @now::timestamptz)
  OR (pickup_checks = 0 AND pickup_at <= @check_before::timestamptz)
  OR (pickup_checks > 0 AND pickup_checks < @checks::integer AND pickup_checked_at <= @again_before::timestamptz))
ORDER BY pickup_at
LIMIT 100;

-- name: MarkPickupReminded :exec
UPDATE negotiations SET pickup_reminded_at = @now WHERE id = @id;

-- name: MarkPickupChecked :exec
UPDATE negotiations SET pickup_checks = pickup_checks + 1, pickup_checked_at = @now WHERE id = @id;

-- name: BlankOldPickupStepPlaces :execrows
-- The same in the questions that held a pickup: a closed one's step keeps
-- its time, not the place or name; so does an open one that expired.
UPDATE approvals SET step = jsonb_set(step, '{pickup}', ((step->'pickup') - 'seller_name') || '{"place": ""}'::jsonb)
WHERE (status <> 'open' OR expires_at < @before::timestamptz) AND jsonb_typeof(step->'pickup') = 'object'
  AND (step->'pickup'->>'place' <> '' OR step->'pickup' ? 'seller_name')
  AND (step->'pickup'->>'at')::timestamptz < @before::timestamptz;

-- name: BlankOldPickupPlaces :execrows
-- The seller's address and name, PickupPlaceRetention after the pickup; the
-- Telegram messages that showed them follow (RetireBlankedPickupMessages).
-- pickup_blanked_at marks it, also for one an older build blanked without it.
UPDATE negotiations SET pickup_place = '', pickup_seller_name = '', pickup_blanked_at = sqlc.arg(now)::timestamptz
WHERE pickup_at < @before::timestamptz AND (pickup_place <> '' OR pickup_seller_name <> '' OR pickup_blanked_at IS NULL);

-- name: RetireBlankedPickupMessages :execrows
-- The Telegram messages that can show a pickup's place and the seller's
-- name, PickupPlaceRetention after that pickup (#101). They turn neutral
-- (BuyerMessagesToRetire takes a row without its account):
--   - a notice of a pickup event, by the time of the pickup it belongs to
--     (the newest "pickup" event up to it), so one of a pickup moved or
--     dropped since goes on its own time too;
--   - a question that held a pickup, closed or past its time, as
--     BlankOldPickupStepPlaces blanks it.
-- A notice not sent yet, or a "Gelukt?" not answered, goes too: this long
-- after the pickup, that is meant.
-- The status message is drawn again instead (BuyerStatusToUpdate).
UPDATE telegram_buyer_messages m SET user_id = NULL, updated_at = @now
WHERE m.user_id IS NOT NULL AND (
  m.kind = 'notice' AND EXISTS (SELECT FROM negotiation_events e
    WHERE e.negotiation_id = m.negotiation_id AND e.seq = m.event_seq AND e.kind IN ('pickup', 'pickup_reminder', 'pickup_check')
      AND (SELECT (p.data->>'at_ms')::bigint FROM negotiation_events p
        WHERE p.negotiation_id = e.negotiation_id AND p.seq <= e.seq AND p.kind = 'pickup' AND p.data ? 'at_ms'
        ORDER BY p.seq DESC LIMIT 1) < (extract(epoch FROM @before::timestamptz) * 1000)::bigint)
  OR m.kind = 'question' AND EXISTS (SELECT FROM approvals a WHERE a.id = m.approval_id AND jsonb_typeof(a.step->'pickup') = 'object'
    AND (a.step->'pickup'->>'at')::timestamptz < @before::timestamptz AND (a.status <> 'open' OR a.expires_at < @before::timestamptz)));

-- name: StopPickupChecks :exec
-- The user answered "Gelukt?": it isn't asked again.
UPDATE negotiations SET pickup_checks = @checks::integer, pickup_checked_at = @now WHERE id = @id;

-- name: PickupFailedSince :one
-- The user said Niet gelukt to the pickup that holds now (#144).
SELECT EXISTS (SELECT 1 FROM negotiation_events f WHERE f.negotiation_id = @negotiation_id AND f.kind = 'pickup_failed'
  AND f.seq > (SELECT coalesce(max(p.seq), 0) FROM negotiation_events p WHERE p.negotiation_id = @negotiation_id AND p.kind IN ('pickup', 'pickup_cleared'))
)::boolean;

-- name: LastPickupSeq :one
-- The newest event that planned, moved or dropped the pickup: a button under
-- an older reminder or "Gelukt?" is about a pickup that no longer holds.
SELECT coalesce(max(seq), 0)::bigint FROM negotiation_events
WHERE negotiation_id = @negotiation_id AND kind IN ('pickup', 'pickup_cleared');

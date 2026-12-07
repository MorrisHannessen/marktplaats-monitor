-- The AI buyer plans the pickup (#81): when and where, the seller's name, and
-- the reminder and "Gelukt?" that follow.
--
-- Additive: the previous build doesn't read these columns, and writes none of
-- the new event kinds.

-- +goose Up

-- The agreed pickup. pickup_place and pickup_seller_name are the seller's
-- personal data: blanked PickupPlaceRetention after pickup_at, and with the
-- texts (#77). pickup_reminded_at: the reminder went out; pickup_checks and
-- pickup_checked_at: how often "Gelukt?" was asked, and when last.
-- pickup_distance_ok: the user said yes to a pickup further than max_km (or
-- of unknown distance), which holds for moving it later. pickup_step_id: the
-- step that planned it, whose message to the seller confirms it; when that
-- fails to send, the pickup is dropped.
ALTER TABLE negotiations
  ADD COLUMN pickup_at timestamptz,
  ADD COLUMN pickup_place text NOT NULL DEFAULT '',
  ADD COLUMN pickup_seller_name text NOT NULL DEFAULT '',
  ADD COLUMN pickup_reminded_at timestamptz,
  ADD COLUMN pickup_checks integer NOT NULL DEFAULT 0 CHECK (pickup_checks >= 0),
  ADD COLUMN pickup_checked_at timestamptz,
  ADD COLUMN pickup_distance_ok boolean NOT NULL DEFAULT false,
  ADD COLUMN pickup_step_id text NOT NULL DEFAULT '';

-- The reminder and "Gelukt?" find their negotiations by pickup time.
CREATE INDEX negotiations_pickup_idx ON negotiations (pickup_at) WHERE pickup_at IS NOT NULL;

-- New events: pickup (planned or moved, data holds it), pickup_cleared (the
-- user can't make it), pickup_reminder and pickup_check (the app's messages),
-- pickup_failed (the user says it didn't work).
ALTER TABLE negotiation_events DROP CONSTRAINT negotiation_events_kind_check;
ALTER TABLE negotiation_events ADD CONSTRAINT negotiation_events_kind_check CHECK (kind IN ('message_in', 'message_out',
  'bid_in', 'bid_out', 'bid_withdrawn', 'question', 'question_closed', 'answer', 'state', 'reason', 'paused', 'resumed',
  'taken_over', 'handed_back', 'rules', 'action_failed', 'idle',
  'pickup', 'pickup_cleared', 'pickup_reminder', 'pickup_check', 'pickup_failed'));

-- +goose Down

-- The notices of those events first: the older build can't show them.
DELETE FROM telegram_buyer_messages m USING negotiation_events e
WHERE m.kind = 'notice' AND e.negotiation_id = m.negotiation_id AND e.seq = m.event_seq
  AND e.kind IN ('pickup', 'pickup_cleared', 'pickup_reminder', 'pickup_check', 'pickup_failed');
DELETE FROM negotiation_events WHERE kind IN ('pickup', 'pickup_cleared', 'pickup_reminder', 'pickup_check', 'pickup_failed');
ALTER TABLE negotiation_events DROP CONSTRAINT negotiation_events_kind_check;
ALTER TABLE negotiation_events ADD CONSTRAINT negotiation_events_kind_check CHECK (kind IN ('message_in', 'message_out',
  'bid_in', 'bid_out', 'bid_withdrawn', 'question', 'question_closed', 'answer', 'state', 'reason', 'paused', 'resumed',
  'taken_over', 'handed_back', 'rules', 'action_failed', 'idle'));

DROP INDEX negotiations_pickup_idx;
ALTER TABLE negotiations DROP COLUMN pickup_step_id, DROP COLUMN pickup_distance_ok, DROP COLUMN pickup_checked_at, DROP COLUMN pickup_checks,
  DROP COLUMN pickup_reminded_at, DROP COLUMN pickup_seller_name, DROP COLUMN pickup_place, DROP COLUMN pickup_at;

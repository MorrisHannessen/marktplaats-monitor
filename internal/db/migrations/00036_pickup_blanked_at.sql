-- When the pickup's place and the seller's name were blanked (#101): the
-- Telegram messages that showed them follow. The pickup notices and the
-- questions that held the pickup turn neutral, and the status message is
-- drawn again without them. place_drawn_at is the pickup_blanked_at a status
-- message was last drawn after (sent, edited, or given up on), as read
-- before the draw, so only a real redraw ends that.
--
-- The previous build still runs on this: it only adds nullable columns that
-- build doesn't read (sqlc lists its columns by name). A pickup it blanks
-- gets its mark at the next prune of this build (BlankOldPickupPlaces), and
-- one blanked before this counts as blanked now.

-- +goose Up

ALTER TABLE negotiations ADD COLUMN pickup_blanked_at timestamptz;
ALTER TABLE telegram_buyer_messages ADD COLUMN place_drawn_at timestamptz;
UPDATE negotiations SET pickup_blanked_at = now()
WHERE pickup_at < now() - interval '7 days' AND pickup_place = '' AND pickup_seller_name = '';

-- +goose Down

ALTER TABLE telegram_buyer_messages DROP COLUMN place_drawn_at;
ALTER TABLE negotiations DROP COLUMN pickup_blanked_at;

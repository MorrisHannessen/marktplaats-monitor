-- How often a product is checked is no longer a setting: every product is
-- checked every 5 minutes. Products saved with another interval move to it,
-- and one that would wait longer than 5 minutes now is due within 5 minutes.
-- The revision goes up, so an editor that is open still has to reload first.
--
-- The previous build still runs on this: 300 seconds was always allowed.

-- +goose Up

UPDATE watches
SET interval_seconds = 300,
    next_poll_at = LEAST(next_poll_at, now() + interval '5 minutes'),
    revision = revision + 1
WHERE interval_seconds <> 300;

-- +goose Down

-- The old intervals are gone; 5 minutes stays a valid one.
SELECT 1;

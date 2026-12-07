-- The usual asking price of a negotiation's product when it started (#80):
-- the median of the deal it started from, so Afgerond can show what was paid
-- next to it, as it was then. NULL for a negotiation started before this, or
-- without a median.
--
-- The previous build still runs on this: it only adds a nullable column that
-- build doesn't read (sqlc lists its columns by name).

-- +goose Up

ALTER TABLE negotiations ADD COLUMN usual_cents bigint
  CHECK (usual_cents IS NULL OR usual_cents BETWEEN 0 AND 10000000);

-- +goose Down

ALTER TABLE negotiations DROP COLUMN usual_cents;

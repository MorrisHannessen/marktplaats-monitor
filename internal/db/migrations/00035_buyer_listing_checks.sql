-- What the AI buyer knows of a listing and a question (#131, #132, #133):
--
-- * negotiations.bids_*: the bids on the listing as the inbox reader last
--   read them (#75 reads them every 10 minutes while a bid of ours is out):
--   the highest, how many, our own highest, and when. NULL until read.
-- * approvals.scam: the scam verdict when the question was asked
--   ({"level", "percent"}), NULL when there was none. A yes to a scam
--   question holds only while the verdict hasn't risen.
--
-- The previous build still runs on this: it only adds nullable columns that
-- build doesn't read (sqlc lists its columns by name).

-- +goose Up

ALTER TABLE negotiations
  ADD COLUMN bids_read_at timestamptz,
  ADD COLUMN bids_highest_cents bigint CHECK (bids_highest_cents IS NULL OR bids_highest_cents BETWEEN 0 AND 10000000),
  ADD COLUMN bids_count integer CHECK (bids_count IS NULL OR bids_count >= 0),
  ADD COLUMN bids_ours_cents bigint CHECK (bids_ours_cents IS NULL OR bids_ours_cents BETWEEN 0 AND 10000000);

ALTER TABLE approvals ADD COLUMN scam jsonb;

-- +goose Down

ALTER TABLE approvals DROP COLUMN scam;

ALTER TABLE negotiations
  DROP COLUMN bids_read_at,
  DROP COLUMN bids_highest_cents,
  DROP COLUMN bids_count,
  DROP COLUMN bids_ours_cents;

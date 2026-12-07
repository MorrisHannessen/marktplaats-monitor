-- A stranger can't use up someone else's codes (#109): a new code sign-in
-- for an address keeps the codes sent before it, so the owner's code still
-- works. The limits per address and network live in code_limits, which
-- needs no change.
--
-- Additive: the previous build doesn't read the column, and its rows simply
-- have no older codes.

-- +goose Up

-- The hashes of up to two codes sent before code_hash, newest first, all
-- salted with the row's link_hash. A code sign-in accepts any of them.
ALTER TABLE pending_signups ADD COLUMN old_code_hashes bytea[] NOT NULL DEFAULT '{}'
  CHECK (cardinality(old_code_hashes) <= 2);
-- When each of them was sent: each works an hour from then, as its email says.
ALTER TABLE pending_signups ADD COLUMN old_code_sent_at timestamptz[] NOT NULL DEFAULT '{}'
  CHECK (cardinality(old_code_sent_at) <= 2);

-- +goose Down

ALTER TABLE pending_signups DROP COLUMN old_code_sent_at;
ALTER TABLE pending_signups DROP COLUMN old_code_hashes;

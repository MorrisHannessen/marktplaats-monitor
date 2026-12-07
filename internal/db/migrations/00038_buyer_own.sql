-- The account's own phone number and address for the AI buyer's guard
-- (#151), apart from the Koopregels' settings: a build before this one
-- doesn't know them and reads the settings strictly, so in the settings they
-- would turn a rolled-back account into the defaults. Here it ignores them.
--
-- Additive: the previous build doesn't read this column.

-- +goose Up
ALTER TABLE buyer_accounts ADD COLUMN own jsonb NOT NULL DEFAULT '{}'::jsonb;

-- +goose Down
ALTER TABLE buyer_accounts DROP COLUMN own;

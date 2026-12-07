-- The Koopregels (#76): what the AI buyer may do on its own. Per product in
-- watches.buy_rules (config.BuyRules), per account in buyer_accounts
-- (config.BuyerAccount), both as versioned JSON. Every product starts off,
-- existing ones included. buy_rules_revision is the rules' own revision, so
-- saving them neither conflicts with an open settings tab nor makes a running
-- check's results stale (watches.revision).
--
-- The previous build still runs on this: sqlc names every column it reads,
-- its inserts leave the new columns to their defaults, and it doesn't know
-- the new table.

-- +goose Up

ALTER TABLE watches
  ADD COLUMN buy_rules jsonb NOT NULL DEFAULT '{"version": 1, "mode": "off"}'
    CHECK (jsonb_typeof(buy_rules) = 'object'),
  ADD COLUMN buy_rules_revision bigint NOT NULL DEFAULT 1 CHECK (buy_rules_revision > 0);

-- No row: the defaults, without a spend cap.
CREATE TABLE buyer_accounts (
  user_id uuid PRIMARY KEY REFERENCES users ON DELETE CASCADE,
  settings jsonb NOT NULL CHECK (jsonb_typeof(settings) = 'object'),
  revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
  updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down

DROP TABLE buyer_accounts;
ALTER TABLE watches DROP COLUMN buy_rules, DROP COLUMN buy_rules_revision;

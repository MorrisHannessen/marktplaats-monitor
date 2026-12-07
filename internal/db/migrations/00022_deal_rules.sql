-- The deal rules (config.DealRules), which an admin changes on the Dealregels
-- page instead of in the code. Every save is a new row, so the page can show
-- the last changes and put an older version back; the newest row holds. No
-- row: the rules the app had before the page (config.DefaultDealRules).
--
-- The previous build still runs on this: it adds a table that build doesn't
-- read, and keeps its own built-in rules.

-- +goose Up

CREATE TABLE deal_rules (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  -- The rules as JSON; fields a newer build adds take their default.
  rules jsonb NOT NULL CHECK (jsonb_typeof(rules) = 'object'),
  saved_at timestamptz NOT NULL DEFAULT now(),
  -- The admin who saved them; empty once that account is gone.
  saved_by uuid REFERENCES users (id) ON DELETE SET NULL
);

-- +goose Down

DROP TABLE deal_rules;

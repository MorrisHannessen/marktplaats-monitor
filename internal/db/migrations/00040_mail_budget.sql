-- What the app may email in total (#106): a row per hour, counted while an
-- email is queued, so one address can't use up the provider's quota for
-- everyone. Not the emails table: a resend or a deleted account deletes rows
-- there. The previous build doesn't use it.

-- +goose Up

CREATE TABLE mail_budget (
  starts_at timestamptz PRIMARY KEY CHECK (starts_at = date_trunc('hour', starts_at, 'UTC')),
  -- Emails queued in this hour.
  sent integer NOT NULL DEFAULT 0 CHECK (sent >= 0),
  -- Requests refused in this hour because the budget was used up: someone
  -- got 429 mail.budget, or a reset link didn't go.
  refused integer NOT NULL DEFAULT 0 CHECK (refused >= 0),
  -- Alert emails held back in this hour: alerts may use half the budget.
  alerts_held integer NOT NULL DEFAULT 0 CHECK (alerts_held >= 0)
);

-- +goose Down

DROP TABLE mail_budget;

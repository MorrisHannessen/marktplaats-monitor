-- The AI buyer agent (#78): its own pause, apart from the scam check's, and what
-- it spent per negotiation.
--
-- Additive: the previous build doesn't read these columns.

-- +goose Up

-- The buyer's pause: until when, why (budget or error) and the reason as a
-- note. The scam check's pause (openai_*) is for the scam check; the buyer
-- reads and sets that one only for what both share, the key and OpenAI's limit.
ALTER TABLE app_state
  ADD COLUMN buyer_paused_until timestamptz,
  ADD COLUMN buyer_pause_reason text NOT NULL DEFAULT ''
    CHECK (buyer_pause_reason IN ('', 'budget', 'error')),
  ADD COLUMN buyer_last_error text NOT NULL DEFAULT '';

-- What the agent spent on a negotiation, every paid call counted, and its steps
-- and failures in a row, for the caps until #83.
ALTER TABLE negotiations
  ADD COLUMN ai_calls integer NOT NULL DEFAULT 0 CHECK (ai_calls >= 0),
  ADD COLUMN ai_steps integer NOT NULL DEFAULT 0 CHECK (ai_steps >= 0),
  ADD COLUMN ai_errors integer NOT NULL DEFAULT 0 CHECK (ai_errors >= 0),
  ADD COLUMN ai_cost_micro_usd bigint NOT NULL DEFAULT 0 CHECK (ai_cost_micro_usd >= 0);

-- +goose Down

ALTER TABLE negotiations DROP COLUMN ai_cost_micro_usd, DROP COLUMN ai_errors,
  DROP COLUMN ai_steps, DROP COLUMN ai_calls;

ALTER TABLE app_state DROP COLUMN buyer_last_error, DROP COLUMN buyer_pause_reason,
  DROP COLUMN buyer_paused_until;

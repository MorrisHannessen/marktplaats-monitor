-- The AI scam check moves from a ChatGPT plan to OpenAI's API (#32): an API key
-- an admin pastes on the Connections page, and a daily budget.
--
-- The previous build still runs on this: the tables and columns are new, and it
-- doesn't read them. chatgpt_auth and chatgpt_login stay until a later release,
-- so a rollback still finds its ChatGPT sign-in. The API check keeps its model and
-- its pause in columns of its own, so the two builds can't change each other's
-- while both run, or after a rollback.

-- +goose Up

-- The admin's OpenAI API key, sealed with the app key (internal/secrets), like
-- the other credentials since 00008. key_hint is its last 4 characters, for the
-- card.
CREATE TABLE ai_credentials (
  id boolean PRIMARY KEY DEFAULT true CHECK (id),
  api_key_sealed bytea NOT NULL,
  key_hint text NOT NULL,
  saved_at timestamptz NOT NULL
);

-- What each purpose spent per day in Amsterdam, in millionths of a dollar.
-- 'scam' is the scam check; the buyer agent (#78) adds a purpose of its own.
-- A call reserves what it can cost at most first (reserved_micro_usd), and
-- settles what it really cost from OpenAI's usage (cost_micro_usd).
CREATE TABLE ai_usage (
  purpose text NOT NULL,
  day date NOT NULL,
  calls bigint NOT NULL DEFAULT 0 CHECK (calls >= 0),
  input_tokens bigint NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
  output_tokens bigint NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
  cost_micro_usd bigint NOT NULL DEFAULT 0 CHECK (cost_micro_usd >= 0),
  reserved_micro_usd bigint NOT NULL DEFAULT 0 CHECK (reserved_micro_usd >= 0),
  PRIMARY KEY (purpose, day)
);

-- The model an admin chose for the API check ('' for AI_MODEL), and its pause:
-- until when, why (for /metrics and the card), and the reason as a note.
-- ai_model, ai_paused_until and ai_last_error stay the ChatGPT build's.
ALTER TABLE app_state
  ADD COLUMN openai_model text NOT NULL DEFAULT '',
  ADD COLUMN openai_paused_until timestamptz,
  ADD COLUMN openai_pause_reason text NOT NULL DEFAULT ''
    CHECK (openai_pause_reason IN ('', 'budget', 'spend_limit', 'bad_key', 'error')),
  ADD COLUMN openai_last_error text NOT NULL DEFAULT '';

-- +goose Down

ALTER TABLE app_state DROP COLUMN openai_last_error, DROP COLUMN openai_pause_reason,
  DROP COLUMN openai_paused_until, DROP COLUMN openai_model;

DROP TABLE ai_usage;
DROP TABLE ai_credentials;

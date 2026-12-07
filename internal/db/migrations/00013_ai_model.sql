-- The ChatGPT model of the AI scam check becomes a setting an admin changes
-- on the Connections page, so it changes without a redeploy. Every scraper
-- reads it before each check, and the homepage shows it.
--
-- The previous build still runs on this: it adds a column with a default,
-- which that build doesn't read. While it runs, it uses CHATGPT_MODEL.

-- +goose Up

-- The model an admin chose. Empty while there is no choice: then the app uses
-- CHATGPT_MODEL, or gpt-6-luna without it.
ALTER TABLE app_state ADD COLUMN ai_model text NOT NULL DEFAULT '';

-- +goose Down

ALTER TABLE app_state DROP COLUMN ai_model;

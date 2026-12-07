-- +goose Up
-- The plain secret columns from before the app key. Since 00023 no build reads or
-- writes them, so the previous release keeps working without them.
ALTER TABLE telegram_credentials DROP COLUMN bot_token;
ALTER TABLE chatgpt_auth DROP COLUMN access_token, DROP COLUMN refresh_token, DROP COLUMN id_token;

-- +goose Down
ALTER TABLE chatgpt_auth ADD COLUMN access_token text NOT NULL DEFAULT '',
  ADD COLUMN refresh_token text NOT NULL DEFAULT '', ADD COLUMN id_token text NOT NULL DEFAULT '';
ALTER TABLE telegram_credentials ADD COLUMN bot_token text NOT NULL DEFAULT '';

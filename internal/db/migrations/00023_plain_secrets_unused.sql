-- +goose Up
-- The plain secret columns from before the app key (00008) are no longer read or
-- written: the sealed columns are the only home of the Telegram bot token and the
-- ChatGPT tokens. Defaults let this build leave them out of its inserts, so the
-- next release can drop them while this one still runs. The previous build still
-- writes '' into them, which keeps working.
ALTER TABLE telegram_credentials ALTER COLUMN bot_token SET DEFAULT '';
ALTER TABLE chatgpt_auth ALTER COLUMN access_token SET DEFAULT '', ALTER COLUMN refresh_token SET DEFAULT '';

-- +goose Down
ALTER TABLE chatgpt_auth ALTER COLUMN access_token DROP DEFAULT, ALTER COLUMN refresh_token DROP DEFAULT;
ALTER TABLE telegram_credentials ALTER COLUMN bot_token DROP DEFAULT;

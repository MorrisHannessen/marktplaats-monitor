-- +goose Up
-- Credentials for outside services are sealed with the app key (internal/secrets).
-- These columns hold the sealed values. The app seals what's still plain when it
-- starts and empties the plain columns, which go in a later release: the previous
-- build still reads them. Marktplaats' secret column was already encrypted, and
-- stays as it is.
ALTER TABLE telegram_credentials ADD COLUMN bot_token_sealed bytea;

-- One sealed JSON with the access, refresh and ID tokens.
ALTER TABLE chatgpt_auth ADD COLUMN tokens_sealed bytea;
ALTER TABLE chatgpt_auth DROP CONSTRAINT chatgpt_auth_access_token_check;

-- +goose Down
ALTER TABLE chatgpt_auth ADD CONSTRAINT chatgpt_auth_access_token_check CHECK (access_token <> '') NOT VALID;
ALTER TABLE chatgpt_auth DROP COLUMN tokens_sealed;
ALTER TABLE telegram_credentials DROP COLUMN bot_token_sealed;

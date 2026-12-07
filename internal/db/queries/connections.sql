-- name: TelegramBotToken :one
SELECT bot_token_sealed FROM telegram_credentials;

-- name: TelegramBotTokenForUpdate :one
-- The token, locked while it's sealed again with a new key.
SELECT bot_token_sealed FROM telegram_credentials FOR UPDATE;

-- name: SaveTelegramCredentials :exec
-- The token sealed with the app key. The shared chat is on its way out: a new row
-- has no chat and an old one keeps what it has.
INSERT INTO telegram_credentials (bot_token_sealed, chat_id) VALUES (@bot_token_sealed, '')
ON CONFLICT (id) DO UPDATE SET bot_token_sealed = excluded.bot_token_sealed;

-- name: ChatGPTTokensSealedForUpdate :one
-- The ChatGPT sign-in from before #32, locked while reseal seals it with a new
-- app key. This build doesn't use it, but a rollback to the release before does,
-- until a later release drops the table.
SELECT tokens_sealed FROM chatgpt_auth FOR UPDATE;

-- name: SetChatGPTTokensSealed :exec
UPDATE chatgpt_auth SET tokens_sealed = @tokens_sealed;

-- name: MarktplaatsAccount :one
SELECT * FROM marktplaats_account;

-- name: SaveMarktplaatsAccount :exec
INSERT INTO marktplaats_account (account_id, name, secret, expires_at) VALUES (@account_id, @name, @secret, @expires_at)
ON CONFLICT (id) DO UPDATE SET
  account_id = excluded.account_id, name = excluded.name, secret = excluded.secret, expires_at = excluded.expires_at;

-- name: RefreshMarktplaatsAccount :exec
UPDATE marktplaats_account SET secret = @secret, expires_at = @expires_at;

-- name: SetMarktplaatsSecret :exec
UPDATE marktplaats_account SET secret = @secret;

-- name: DeleteMarktplaatsAccount :exec
DELETE FROM marktplaats_account;

-- name: MarktplaatsAccountForUpdate :one
-- The account, locked while its tokens are refreshed.
SELECT * FROM marktplaats_account FOR UPDATE;

-- name: InsertOAuthState :exec
INSERT INTO oauth_states (state_hash, expires_at) VALUES (@state_hash, @expires_at);

-- name: TakeOAuthState :execrows
-- Uses up a connection's state; no row means it is unknown, used or expired.
DELETE FROM oauth_states WHERE state_hash = @state_hash AND expires_at > @now;

-- name: DeleteOAuthStates :exec
DELETE FROM oauth_states;

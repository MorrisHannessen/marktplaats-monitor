-- Proving it's you again (#107): see store/reauth.go.

-- name: SessionReauthAt :one
SELECT reauth_at FROM sessions WHERE token_hash = @token_hash;

-- name: SetSessionReauth :exec
UPDATE sessions SET reauth_at = sqlc.narg(reauth_at)::timestamptz WHERE token_hash = @token_hash;

-- name: LockReauthCode :one
SELECT * FROM reauth_codes WHERE token_hash = @token_hash FOR UPDATE;

-- name: PutReauthCode :exec
-- A new code replaces the session's last one; its count goes on.
INSERT INTO reauth_codes (token_hash, code_hash, salt, sent, first_sent_at, last_sent_at, expires_at)
VALUES (@token_hash, @code_hash, @salt, @sent, @first_sent_at, @last_sent_at, @expires_at)
ON CONFLICT (token_hash) DO UPDATE SET code_hash = EXCLUDED.code_hash, salt = EXCLUDED.salt, wrong = 0, sent = EXCLUDED.sent,
  first_sent_at = EXCLUDED.first_sent_at, last_sent_at = EXCLUDED.last_sent_at, expires_at = EXCLUDED.expires_at;

-- name: WrongReauthCode :one
UPDATE reauth_codes SET wrong = wrong + 1 WHERE token_hash = @token_hash RETURNING wrong;

-- name: UseReauthCode :exec
-- A right code, or one tried too often: it can't be used again, but the
-- count of codes sent stays for the limit.
UPDATE reauth_codes SET expires_at = @now WHERE token_hash = @token_hash;

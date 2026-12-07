-- The account page (#17): sessions, the email change and its undo, and
-- deleting and restoring an account.

-- name: UserByID :one
SELECT * FROM users WHERE id = @id;

-- name: SessionWorks :one
-- Whether this request's session still works. The caller holds the account's
-- row, which everything that ends sessions locks too.
SELECT EXISTS (
  SELECT 1 FROM sessions WHERE token_hash = @token_hash AND user_id = @user_id AND expires_at > @now
)::boolean AS works;

-- name: CountOtherSessions :one
-- The account's sessions that still work, besides the one of this request.
SELECT count(*) FROM sessions
WHERE user_id = @user_id AND token_hash <> @token_hash AND expires_at > @now;

-- name: CountEmailChanges :one
-- How many change links an account asked for since @since: replaced ones too.
SELECT count(*) FROM email_tokens WHERE user_id = @user_id AND purpose = 'change' AND created_at > @since;

-- name: EndEmailChanges :exec
-- The account's change links stop working; the rows stay, so they still count.
UPDATE email_tokens SET expires_at = @now
WHERE user_id = @user_id AND purpose = 'change' AND used_at IS NULL AND expires_at > @now;

-- name: CreateEmailToken :exec
INSERT INTO email_tokens (token_hash, user_id, purpose, email, created_at, expires_at)
VALUES (@token_hash, @user_id, @purpose, @email, @created_at, @expires_at);

-- name: PendingEmailChange :one
-- The address waiting for its confirmation: the newest change link that works.
SELECT email, expires_at FROM email_tokens
WHERE user_id = @user_id AND purpose = 'change' AND used_at IS NULL AND expires_at > @now
ORDER BY created_at DESC
LIMIT 1;

-- name: EmailToken :one
-- A link that still works, with its account as it is now. A deleted account's
-- change links don't work; its undo links do (the caller checks).
SELECT t.user_id, t.email, t.created_at, u.email AS account_email, u.role, u.language, u.deleted_at
FROM email_tokens t JOIN users u ON u.id = t.user_id
WHERE t.token_hash = @token_hash AND t.purpose = @purpose AND t.used_at IS NULL AND t.expires_at > @now;

-- name: EmailHeld :one
-- Whether another account's undo link holds this address. For as long as it
-- works, nobody else may take the address, so the undo can't be blocked.
SELECT EXISTS (
  SELECT 1 FROM email_tokens
  WHERE purpose = 'undo' AND email = @email AND user_id <> @user_id AND used_at IS NULL AND expires_at > @now
)::boolean AS held;

-- name: ClaimEmailToken :one
-- The same, holding the link's row until the transaction ends. The caller
-- locks the account's row first.
SELECT t.user_id, t.email, t.created_at
FROM email_tokens t
WHERE t.token_hash = @token_hash AND t.purpose = @purpose AND t.used_at IS NULL AND t.expires_at > @now
FOR UPDATE OF t;

-- name: UseEmailToken :exec
UPDATE email_tokens SET used_at = @now WHERE token_hash = @token_hash;

-- name: DeleteNewerUndoLinks :exec
-- An undo ends its own link and those of later changes. Older undo links keep
-- working: each puts back an address the account had before, so whoever made
-- a second change can't wipe the owner's link with their own.
DELETE FROM email_tokens WHERE user_id = @user_id AND purpose = 'undo' AND created_at >= @since;

-- name: DeleteOldEmailTokens :exec
-- Used and expired links go a day later.
DELETE FROM email_tokens WHERE expires_at < @before OR used_at < @before;

-- name: SetUserEmail :exec
-- The unique index on users.email refuses an address another account has.
UPDATE users SET email = @email WHERE id = @id;

-- name: CancelUserEmails :exec
-- Emails of these kinds still waiting in the outbox go, emptied: their links
-- no longer work.
UPDATE emails SET failed_at = @now, subject = '', text_body = '', html_body = '', last_error = 'replaced'
WHERE user_id = @user_id AND kind = ANY(@kinds::text[]) AND sent_at IS NULL AND failed_at IS NULL;

-- name: LockAccount :one
-- An account's row, held until the transaction ends, with when it was deleted
-- and blocked.
SELECT id, email, role, language, deleted_at, blocked_at FROM users WHERE id = @id FOR UPDATE;

-- name: MarkUserDeleted :one
-- now() is the transaction's start, so the watches archived in the same
-- transaction carry exactly this time: that is how a restore finds them.
UPDATE users SET deleted_at = now() WHERE id = @id AND deleted_at IS NULL
RETURNING now()::timestamptz AS deleted_at;

-- name: ArchiveUserWatches :many
-- Every watch of the account that isn't archived yet, stopped. Its
-- Koopregels go off with BuyRulesOffForUser.
UPDATE watches SET archived_at = now(), enabled = false, check_requested_at = NULL, revision = revision + 1
WHERE user_id = @user_id AND archived_at IS NULL
RETURNING id;

-- name: CancelUserDrafts :exec
UPDATE seller_messages SET state = 'cancelled', reason = @reason
WHERE state = 'draft' AND watch_id IN (SELECT id FROM watches WHERE user_id = @user_id);

-- name: FailUserPriceChecks :exec
-- The account's price checks that haven't finished: nobody waits for them now.
UPDATE search_jobs SET status = 'failed', error = @error, finished_at = now(), started_at = coalesce(started_at, now())
WHERE user_id = @user_id AND status IN ('pending', 'running');

-- name: ReopenRestore :execrows
-- reset-password -restore (#113): a deleted account can be restored for
-- RestoreWindow from now. Its products move along, so the restore still finds
-- them (WatchesArchivedAt). The old password stops working (@password_hash is
-- random), so only the reset link lets anyone in. The subquery reads
-- deleted_at from before this statement.
WITH moved AS (
  UPDATE watches SET archived_at = @now::timestamptz
  WHERE user_id = @user_id::uuid AND archived_at = (SELECT deleted_at FROM users WHERE id = @user_id::uuid)
)
UPDATE users SET deleted_at = @now::timestamptz, password_hash = @password_hash WHERE id = @user_id::uuid AND deleted_at IS NOT NULL;

-- name: WatchesArchivedAt :many
-- The watches a delete archived: their archived_at is the account's deleted_at.
SELECT id FROM watches WHERE user_id = @user_id AND archived_at = @archived_at ORDER BY id;

-- name: RestoreArchivedWatch :execrows
-- Back, still stopped: archiving turned it off. Its Koopregels stay off, also
-- when an older build archived it without switching them off.
UPDATE watches SET archived_at = NULL, revision = revision + 1,
  buy_rules = buy_rules || '{"mode": "off", "pay_without_yes": false}'::jsonb, buy_rules_revision = buy_rules_revision + 1
WHERE id = @id AND archived_at IS NOT NULL;

-- name: ClearUserDeleted :exec
UPDATE users SET deleted_at = NULL WHERE id = @id;

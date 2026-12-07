-- Sign-ups that wait for their code or link (#18).

-- name: LockAccountForSignup :one
-- The account with this address, if any, held until the transaction ends:
-- the same lock every change to an account's address takes.
SELECT id, role, language, deleted_at FROM users WHERE email = @email FOR UPDATE;

-- name: LockPendingSignupByEmail :one
SELECT * FROM pending_signups WHERE email = @email FOR UPDATE;

-- name: DeletePendingSignup :exec
-- Its emails go with it (ON DELETE CASCADE).
DELETE FROM pending_signups WHERE id = @id;

-- name: CreatePendingSignup :one
INSERT INTO pending_signups (
  email, existing, ticket_hash, salt, password_hash, code_hash, link_hash, language, prompt, mcp,
  codes_sent, first_sent_at, last_sent_at, created_at, expires_at, by_code, agent)
VALUES (
  @email, @existing, @ticket_hash, @salt, @password_hash, @code_hash, @link_hash, @language, @prompt, @mcp,
  @codes_sent, @first_sent_at, @last_sent_at, @created_at, @expires_at, @by_code, @agent)
RETURNING id;

-- name: LockEmailAddress :exec
-- One code request for an address at a time, also before it has a row to lock.
SELECT pg_advisory_xact_lock(hashtextextended(lower(@email::text), 7166560006));

-- name: LockCodeSignIn :one
-- A code sign-in (00018) waiting for its code, found by its address.
SELECT * FROM pending_signups WHERE email = @email AND by_code FOR UPDATE;

-- name: AccountForCodeSignIn :one
-- The account a right code signs in to, as it is now.
SELECT id, role, deleted_at, blocked_at FROM users WHERE email = @email;

-- name: CountCodeLimit :one
-- Counts one more for key and returns its count in the window since
-- window_start, this one included. An older count starts again.
INSERT INTO code_limits AS c (key, count, since) VALUES (@key, 1, @now)
ON CONFLICT (key) DO UPDATE SET
  count = CASE WHEN c.since <= @window_start THEN 1 ELSE c.count + 1 END,
  since = CASE WHEN c.since <= @window_start THEN @now ELSE c.since END
RETURNING count;

-- name: CodeLimit :one
-- The count of key in the window since window_start; 0 when there is none.
SELECT coalesce((SELECT count FROM code_limits WHERE key = @key AND since > @window_start), 0)::integer;

-- name: DeleteOldCodeLimits :exec
-- The counts of the last two days stay, and the sign-ins of an address from
-- a network (ok:) those of the last 30 (#109).
DELETE FROM code_limits WHERE (since < @before AND key NOT LIKE 'ok:%') OR since < @known_before;

-- name: TouchCodeLimit :exec
-- Notes key now: since is its last time, not its first.
INSERT INTO code_limits (key, count, since) VALUES (@key, 1, @now)
ON CONFLICT (key) DO UPDATE SET count = 1, since = @now;

-- name: DeleteCodeLimit :exec
DELETE FROM code_limits WHERE key = @key;

-- name: LockCodeKey :exec
-- One check of key's count at a time, so requests at once can't all pass it.
SELECT pg_advisory_xact_lock(hashtextextended(@key::text, 109));

-- name: CodeLimitSince :one
-- When key's count started; the time it is asked when there is none.
SELECT coalesce((SELECT since FROM code_limits WHERE key = @key), @now::timestamptz)::timestamptz;

-- name: SetFirstPassword :execrows
-- The first password of an account made with a code. 0 rows: it has one.
UPDATE users SET salt = @salt, password_hash = @password_hash, password_set = true
WHERE id = @id AND NOT password_set AND deleted_at IS NULL AND blocked_at IS NULL;

-- name: CreateCodeUser :one
-- CreateUser for an account made with a code: its password is random and
-- unknown, until its owner chooses one.
INSERT INTO users (email, salt, password_hash, language, password_set)
SELECT @email::citext, @salt::bytea, @password_hash::bytea, @language::text, false
WHERE NOT EXISTS (
  SELECT 1 FROM email_tokens
  WHERE purpose = 'undo' AND email = @email::citext AND used_at IS NULL AND expires_at > now()
)
ON CONFLICT (email) DO NOTHING
RETURNING id;

-- name: PendingSignupByTicket :one
SELECT * FROM pending_signups WHERE ticket_hash = @ticket_hash;

-- name: LockPendingSignupByTicket :one
SELECT * FROM pending_signups WHERE ticket_hash = @ticket_hash FOR UPDATE;

-- name: PendingSignupByLink :one
-- A link that still works: never for an address that has an account, whose
-- link was never sent.
SELECT * FROM pending_signups
WHERE link_hash = @link_hash AND NOT existing AND done_at IS NULL AND expires_at > @now;

-- name: LockPendingSignupByLink :one
SELECT * FROM pending_signups
WHERE link_hash = @link_hash AND NOT existing AND done_at IS NULL AND expires_at > @now
FOR UPDATE;

-- name: WrongSignupCode :one
UPDATE pending_signups SET wrong_tries = wrong_tries + 1 WHERE id = @id RETURNING wrong_tries;

-- name: AddCodeSignInCode :exec
-- Another code for an open code sign-in (#109): the one before it, and the
-- one before that, keep working, each for an hour from its own email.
UPDATE pending_signups SET
  old_code_hashes = (ARRAY[code_hash] || old_code_hashes)[1:2], code_hash = @code_hash,
  old_code_sent_at = (ARRAY[last_sent_at] || old_code_sent_at)[1:2],
  existing = @existing, language = @language, agent = @agent,
  codes_sent = @codes_sent, first_sent_at = @first_sent_at, last_sent_at = @last_sent_at, expires_at = @expires_at
WHERE id = @id;

-- name: NewSignupCode :exec
-- Resend: a new code and link, so the old ones stop working.
UPDATE pending_signups SET
  code_hash = @code_hash, link_hash = @link_hash, wrong_tries = 0,
  codes_sent = @codes_sent, first_sent_at = @first_sent_at, last_sent_at = @last_sent_at, expires_at = @expires_at
WHERE id = @id;

-- name: SignupDone :exec
UPDATE pending_signups SET done_at = @now WHERE id = @id;

-- name: DeleteOldPendingSignups :exec
-- Done and expired sign-ups go a day later, with their emails.
DELETE FROM pending_signups WHERE coalesce(done_at, expires_at) < @before::timestamptz;

-- name: QueueSignupEmail :one
INSERT INTO emails (signup_id, address, kind, subject, text_body, html_body, created_at, expires_at, next_attempt_at)
VALUES (@signup_id, @address, @kind, @subject, @text_body, @html_body, @created_at, @expires_at, @created_at)
RETURNING id;

-- name: CancelSignupEmails :exec
-- A new code ends the emails with the old one that weren't sent yet.
UPDATE emails SET failed_at = @now, subject = '', text_body = '', html_body = '', last_error = 'replaced'
WHERE signup_id = @signup_id AND sent_at IS NULL AND failed_at IS NULL;

-- name: CountAccountExistsEmails :one
-- "Je hebt al een account" goes to an account at most once a day.
SELECT count(*) FROM emails WHERE user_id = @user_id AND kind = 'account_exists' AND created_at > @since;

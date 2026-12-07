-- name: CreateUser :one
-- No row when the email address is taken, or held by another account's undo
-- link (#17): for 7 days the old address may still take its account back.
INSERT INTO users (email, salt, password_hash, language)
SELECT @email::citext, @salt::bytea, @password_hash::bytea, @language::text
WHERE NOT EXISTS (
  SELECT 1 FROM email_tokens
  WHERE purpose = 'undo' AND email = @email::citext AND used_at IS NULL AND expires_at > now()
)
ON CONFLICT (email) DO NOTHING
RETURNING id;

-- name: UserByEmail :one
SELECT * FROM users WHERE email = @email;

-- name: SetUserLanguage :execrows
UPDATE users SET language = @language WHERE id = @id;

-- name: WatchLanguage :one
-- The language of the account a watch belongs to, or the default for a watch
-- without one: the old owner login's, until make-admin moves it to an account.
SELECT coalesce(u.language, 'nl')::text AS language
FROM watches w
LEFT JOIN users u ON u.id = w.user_id
WHERE w.id = @id;

-- name: CountAdmins :one
SELECT count(*) FROM users WHERE role = 'admin';

-- name: SetUserRole :exec
-- Only the migrate login may run this: the app has no UPDATE on role.
UPDATE users SET role = @role WHERE id = @id;

-- name: ClaimOwnerWatches :execrows
-- Gives the old owner login's products to an account, archived ones too.
UPDATE watches SET user_id = @user_id WHERE user_id IS NULL;

-- name: ClaimOwnerSearchJobs :execrows
-- Gives the old owner login's price checks to an account.
UPDATE search_jobs SET user_id = @user_id WHERE user_id IS NULL;

-- name: DeleteOwnerSessions :exec
-- Sessions a copy of the previous release made after the migration removed the
-- owner's: they sign in nobody, and a later NOT NULL on user_id needs them gone.
DELETE FROM sessions WHERE user_id IS NULL;

-- name: CountDraftWatches :one
-- How many of an account's watches make message drafts.
SELECT count(*) FROM watches WHERE user_id = @user_id AND message_mode <> 'off';

-- name: RevokeMessageDrafts :many
-- Turns message drafts and the Koopregels off on all of an account's watches,
-- archived ones too, so restoring one doesn't bring them back. The new revision
-- makes a check or a save that read the old settings throw its work away, also
-- on a watch that had none.
UPDATE watches SET message_mode = 'off', revision = revision + 1,
  buy_rules = buy_rules || '{"mode": "off", "pay_without_yes": false}'::jsonb, buy_rules_revision = buy_rules_revision + 1
WHERE user_id = @user_id
RETURNING id;

-- name: DeleteExpiredSessions :exec
DELETE FROM sessions WHERE expires_at <= @now;

-- name: CreateSession :exec
-- Every new session is a sign-in, so it counts as proof it's the owner
-- (#107); EndSessions passes on the old one's instead (SetSessionReauth).
-- An account keeps at most 20 sessions (#113): the one signed in longest ago
-- goes. The DELETE sees the sessions from before this INSERT, so it keeps 19.
WITH trimmed AS (
  DELETE FROM sessions WHERE user_id = @user_id AND token_hash IN (
    SELECT token_hash FROM sessions WHERE user_id = @user_id ORDER BY created_at DESC, token_hash DESC OFFSET 19)
)
INSERT INTO sessions (token_hash, user_id, created_at, expires_at, reauth_at) VALUES (@token_hash, @user_id, @created_at, @expires_at, @created_at);

-- name: CreateSessionIfPassword :execrows
-- A session for a sign-in, only while the password it checked is still the
-- account's and the account isn't deleted or blocked, and the sign-in's time on
-- the account. The UPDATE waits for a password reset or a block that holds the
-- row, and then sees what it changed: a sign-in that checked the old password
-- while the reset ran gets no session, instead of one the reset didn't end.
-- At most 20 sessions, like CreateSession; the trim reads signed_in, so it
-- runs only after the UPDATE holds the row (no deadlock with a password
-- change, which holds the row first) and only when a session is made.
WITH signed_in AS (
  UPDATE users SET last_sign_in_at = @created_at::timestamptz
  WHERE id = @user_id::uuid AND password_hash = @password_hash::bytea AND deleted_at IS NULL AND blocked_at IS NULL
  RETURNING id
), trimmed AS (
  DELETE FROM sessions WHERE user_id IN (SELECT id FROM signed_in) AND token_hash IN (
    SELECT s.token_hash FROM sessions s WHERE s.user_id IN (SELECT id FROM signed_in) ORDER BY s.created_at DESC, s.token_hash DESC OFFSET 19)
)
INSERT INTO sessions (token_hash, user_id, created_at, expires_at, reauth_at)
SELECT @token_hash::bytea, id, @created_at::timestamptz, @expires_at::timestamptz, @created_at::timestamptz FROM signed_in;

-- name: SetLastSignIn :exec
-- A confirmed sign-up starts its first session (#18).
UPDATE users SET last_sign_in_at = @now WHERE id = @id;

-- name: LoginLocked :one
-- Whether the client is locked out of signing in, without counting an attempt.
SELECT coalesce((SELECT locked_until > @now FROM login_attempts WHERE ip = @ip), false)::boolean AS locked;

-- name: GetSession :one
-- The session's account, with its role as it is now, so a change of role takes
-- effect at once. A session without an account (the old owner login, from a
-- copy of the previous release during a deploy) finds nothing, and neither
-- does one of a deleted or blocked account.
SELECT u.id, u.email, u.role, u.language, s.expires_at FROM sessions s JOIN users u ON u.id = s.user_id
WHERE s.token_hash = @token_hash AND u.deleted_at IS NULL AND u.blocked_at IS NULL;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE token_hash = @token_hash;

-- name: LoginAttempt :one
-- Counts a sign-in attempt before its password is checked, so attempts sent
-- at the same time are counted too. It returns whether the client is locked
-- out: during a lockout, or when this attempt is one more than @max_attempts,
-- which starts a lockout until @locked_until. Attempts stop counting once the
-- client made none since @forget_before: failures_at, not updated_at, which
-- sign-ups, contact messages and password resets move too (#121). A row
-- without failures_at (made or counted by a build before 00041) falls back
-- to updated_at. An attempt that LoginSucceeded takes back still moves
-- failures_at.
INSERT INTO login_attempts AS a (ip, failures, failures_at, updated_at) VALUES (@ip, 1, @now::timestamptz, @now::timestamptz)
ON CONFLICT (ip) DO UPDATE SET
  failures = CASE WHEN a.locked_until > excluded.updated_at THEN a.failures
                  WHEN coalesce(a.failures_at, a.updated_at) < @forget_before::timestamptz THEN 1
                  WHEN a.failures + 1 > @max_attempts::integer THEN 0 ELSE a.failures + 1 END,
  locked_until = CASE WHEN a.locked_until > excluded.updated_at THEN a.locked_until
                      WHEN coalesce(a.failures_at, a.updated_at) < @forget_before::timestamptz THEN a.locked_until
                      WHEN a.failures + 1 > @max_attempts::integer THEN @locked_until::timestamptz ELSE a.locked_until END,
  failures_at = CASE WHEN a.locked_until > excluded.updated_at THEN a.failures_at ELSE excluded.failures_at END,
  updated_at = excluded.updated_at
RETURNING coalesce(locked_until > @now, false)::boolean AS locked;

-- name: LoginSucceeded :exec
-- A right password takes back its own attempt, and only that one: the wrong
-- ones before it still count, whichever account it was for. Clearing them
-- would let anyone sign in to their own account between guesses at someone
-- else's (#102).
UPDATE login_attempts SET failures = greatest(failures - 1, 0) WHERE ip = @ip;

-- name: CountSignup :one
-- Counts a new account from an IP and returns how many it made in the hour
-- since the first of them; an hour later the count starts again.
INSERT INTO login_attempts AS a (ip, signups, signups_since, updated_at) VALUES (@ip, 1, @now, @now)
ON CONFLICT (ip) DO UPDATE SET
  signups = CASE WHEN a.signups_since IS NULL OR a.signups_since <= @window_start THEN 1 ELSE a.signups + 1 END,
  signups_since = CASE WHEN a.signups_since IS NULL OR a.signups_since <= @window_start THEN excluded.signups_since ELSE a.signups_since END,
  updated_at = excluded.updated_at
RETURNING signups;

-- name: DeleteOldLoginAttempts :exec
DELETE FROM login_attempts WHERE updated_at < @before;

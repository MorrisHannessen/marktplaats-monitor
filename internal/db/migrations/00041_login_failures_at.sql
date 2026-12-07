-- When an address last counted a sign-in attempt (#121). Failures are
-- forgotten after a quiet time measured on this column: updated_at also moves
-- for sign-ups, contact messages and password resets, so on it a client that
-- sent one of those every few minutes kept its failures forever.
--
-- Additive: the previous build doesn't read this column. Failures it counts
-- leave failures_at as it was: LoginAttempt falls back to updated_at where it
-- is NULL, and a row it counted on with an old failures_at gets a fresh set
-- of tries once.

-- +goose Up
ALTER TABLE login_attempts ADD COLUMN failures_at timestamptz;
UPDATE login_attempts SET failures_at = updated_at WHERE failures > 0;

-- +goose Down
ALTER TABLE login_attempts DROP COLUMN failures_at;

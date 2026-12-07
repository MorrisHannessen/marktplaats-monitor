-- Every account gets a role (#15): 'admin' or 'user', the default. The separate
-- owner login (APP_USERNAME and APP_PASSWORD) goes away: its owner signs up like
-- everyone else, and `make-admin <email>` makes that account an admin and moves
-- the rows with a NULL user_id to it.
--
-- The previous build still runs on this: it inserts only the three columns the
-- app keeps, and it never updates users. user_id becomes NOT NULL in a later
-- release, once make-admin has run.

-- +goose Up

ALTER TABLE users ADD COLUMN role text NOT NULL DEFAULT 'user' CHECK (role IN ('admin', 'user'));

-- The owner's sessions: the owner signs in again with the new account.
DELETE FROM sessions WHERE user_id IS NULL;

-- Only monitor_migrate may change a role, so a bug in a web handler, or someone
-- with the app's database login, cannot make an admin. A later migration that
-- adds a column to users the app has to write grants that column the same way.
-- monitor_app exists on every server, but not always on a test database.
-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'monitor_app') THEN
    REVOKE INSERT, UPDATE ON users FROM monitor_app;
    GRANT INSERT (email, salt, password_hash), UPDATE (email, salt, password_hash) ON users TO monitor_app;
  END IF;
END
$$;
-- +goose StatementEnd

-- +goose Down

-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'monitor_app') THEN
    GRANT INSERT, UPDATE ON users TO monitor_app;
  END IF;
END
$$;
-- +goose StatementEnd

ALTER TABLE users DROP COLUMN role;

-- The language of each account (#29): the app, its errors, the Telegram alerts
-- and the emails use it. The column has a default, so the previous build still
-- runs on this: it inserts only the columns it keeps.

-- +goose Up

ALTER TABLE users
  ADD COLUMN language text NOT NULL DEFAULT 'nl' CHECK (language IN ('nl', 'en'));

-- The app may write only the columns of users it is granted (00004_roles.sql).
-- monitor_app exists on every server, but not always on a test database.
-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'monitor_app') THEN
    GRANT INSERT (language), UPDATE (language) ON users TO monitor_app;
  END IF;
END
$$;
-- +goose StatementEnd

-- +goose Down

-- Dropping the column drops its grants too.
ALTER TABLE users DROP COLUMN language;

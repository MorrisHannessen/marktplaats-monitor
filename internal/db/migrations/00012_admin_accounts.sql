-- The admin page for accounts: an admin can block an account, and sees when
-- each one last signed in. Roles still change only on the server.
--
-- The previous build still runs on this: it adds two nullable columns. It
-- doesn't know blocked_at, so while it runs a blocked account can sign in
-- again and its products are checked.

-- +goose Up

-- When an admin blocked the account; NULL while it isn't. A blocked account
-- can't sign in, its sessions don't count, and its products aren't checked.
ALTER TABLE users ADD COLUMN blocked_at timestamptz;
-- When the account last signed in with its password, or confirmed its
-- sign-up. NULL for accounts that haven't since this migration.
ALTER TABLE users ADD COLUMN last_sign_in_at timestamptz;

-- The app blocks accounts and notes sign-ins, so it may write these columns,
-- next to the ones #15 and #17 granted. It still can't change a role.
-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'monitor_app') THEN
    GRANT UPDATE (blocked_at, last_sign_in_at) ON users TO monitor_app;
  END IF;
END
$$;
-- +goose StatementEnd

-- +goose Down

-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'monitor_app') THEN
    REVOKE UPDATE (blocked_at, last_sign_in_at) ON users FROM monitor_app;
  END IF;
END
$$;
-- +goose StatementEnd
ALTER TABLE users DROP COLUMN last_sign_in_at;
ALTER TABLE users DROP COLUMN blocked_at;

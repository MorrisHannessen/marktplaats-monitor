-- The signed-in Marktplaats session itself, for the AI buyer (#74), on the
-- state table #75 made (00029). The session (cookies, User-Agent, CSRF token)
-- is sealed with the app key for the place "marktplaats_sessions.sealed:<user_id>",
-- so one account's row can't be opened as another's. It is never returned by
-- an API or logged. See docs/BUYER-SESSION.md.
--
-- A row that isn't usable keeps no session: a trigger clears sealed on every
-- write of needs_login or blocked, also the previous build's, which doesn't
-- know the column (a CHECK would make its writes fail). A row without sealed
-- is treated as needs_login, whatever its status.
--
-- The previous build still runs on this: it reads its own columns by name and
-- doesn't write the new ones.

-- +goose Up

ALTER TABLE marktplaats_sessions
  ADD COLUMN sealed bytea,
  -- When the account connected this session; NULL while none is connected.
  ADD COLUMN connected_at timestamptz,
  -- The last answer Marktplaats gave on this session; keep-alive skips a
  -- session used since.
  ADD COLUMN used_at timestamptz,
  -- Requests sent on the session on requests_on (Europe/Amsterdam), counted
  -- before each one goes out and held to a cap a day. Disconnecting keeps
  -- them.
  ADD COLUMN requests_on date,
  ADD COLUMN requests_today integer NOT NULL DEFAULT 0 CHECK (requests_today >= 0);

-- +goose StatementBegin
CREATE FUNCTION marktplaats_sessions_drop_sealed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.status IN ('needs_login', 'blocked') THEN
    NEW.sealed := NULL;
  END IF;
  RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER marktplaats_sessions_drop_sealed BEFORE INSERT OR UPDATE ON marktplaats_sessions
  FOR EACH ROW EXECUTE FUNCTION marktplaats_sessions_drop_sealed();

-- +goose Down

DROP TRIGGER marktplaats_sessions_drop_sealed ON marktplaats_sessions;
DROP FUNCTION marktplaats_sessions_drop_sealed();
ALTER TABLE marktplaats_sessions
  DROP COLUMN requests_today, DROP COLUMN requests_on, DROP COLUMN used_at,
  DROP COLUMN connected_at, DROP COLUMN sealed;

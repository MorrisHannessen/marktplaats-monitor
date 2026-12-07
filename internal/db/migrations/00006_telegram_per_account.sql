-- Telegram per account (#30): every account links its own chat to the shared
-- bot with a one-time code, and alerts go to the chat of the watch's owner.
--
-- The previous build still runs on this: it only adds tables and columns with a
-- default, and telegram_credentials.chat_id stays until a later release.

-- +goose Up

-- A chat ID isn't sealed (#24): it's useless without the bot token, and the
-- update loop looks rows up by it.
CREATE TABLE telegram_chats (
  user_id uuid PRIMARY KEY REFERENCES users ON DELETE CASCADE,
  chat_id bigint NOT NULL UNIQUE,
  first_name text NOT NULL,
  linked_at timestamptz NOT NULL,
  -- The user blocked the bot. Nothing is sent to the chat until they unblock it.
  blocked_at timestamptz,
  -- Telegram asked us to wait with this chat until then.
  retry_at timestamptz,
  -- The test messages in the hour that started at test_window_at.
  test_count integer NOT NULL DEFAULT 0 CHECK (test_count >= 0),
  test_window_at timestamptz
);

-- Only the hash of a code is kept, as with sessions. A new code marks the older
-- ones as used, so only the newest works and they still count for the hourly
-- limit.
CREATE TABLE telegram_link_codes (
  code_hash bytea PRIMARY KEY CHECK (length(code_hash) = 32),
  user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  created_at timestamptz NOT NULL,
  expires_at timestamptz NOT NULL,
  used_at timestamptz
);
CREATE INDEX telegram_link_codes_user_id_idx ON telegram_link_codes (user_id, created_at);

ALTER TABLE app_state
  -- The next update to read, and when that was set: Telegram picks a random ID
  -- after a week without updates, so an old offset can't be trusted.
  ADD COLUMN telegram_update_offset bigint NOT NULL DEFAULT 0,
  ADD COLUMN telegram_update_at timestamptz,
  -- The bot the token belongs to. Here and not on telegram_credentials, which
  -- has no row when the token comes from the environment.
  ADD COLUMN telegram_bot_id bigint,
  ADD COLUMN telegram_bot_username text NOT NULL DEFAULT '';

-- +goose Down

ALTER TABLE app_state
  DROP COLUMN telegram_bot_username,
  DROP COLUMN telegram_bot_id,
  DROP COLUMN telegram_update_at,
  DROP COLUMN telegram_update_offset;
DROP TABLE telegram_link_codes;
DROP TABLE telegram_chats;

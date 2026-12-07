-- The AI buyer's switches, stops and notices (#83).
--
-- Additive: the previous build doesn't read these. It doesn't know the
-- switches either, so a rollback turns the buyer on again for every admin:
-- set BUYER_SEND_ENABLED=false first (docs/OPERATIONS.md).

-- +goose Up

-- Per account: switched on by an admin (no row, or enabled_at NULL: off), and
-- stopped by the user. A table of its own, so buyer_accounts stays the
-- Koopregels, saved by revision.
CREATE TABLE buyer_switches (
  user_id uuid PRIMARY KEY REFERENCES users ON DELETE CASCADE,
  enabled_at timestamptz,
  enabled_by uuid REFERENCES users ON DELETE SET NULL,
  stopped_at timestamptz,
  stopped_via text NOT NULL DEFAULT '' CHECK (stopped_via IN ('', 'dashboard', 'telegram', 'mcp')),
  updated_at timestamptz NOT NULL
);

-- For everyone: an admin stopped the buyer.
ALTER TABLE app_state
  ADD COLUMN buyer_stopped_at timestamptz,
  ADD COLUMN buyer_stopped_by uuid;

-- The accounts the buyer may act for now, the one rule every claim and check
-- reads: an admin (until #83's art. 50 decision opens it) that isn't blocked
-- or deleted, switched on, not stopped, and the buyer not stopped for all.
CREATE VIEW buyer_on AS
SELECT u.id AS user_id FROM users u JOIN buyer_switches w ON w.user_id = u.id
WHERE u.role = 'admin' AND u.blocked_at IS NULL AND u.deleted_at IS NULL
  AND w.enabled_at IS NOT NULL AND w.stopped_at IS NULL
  AND NOT EXISTS (SELECT FROM app_state s WHERE s.buyer_stopped_at IS NOT NULL);

-- Per product: the user paused the buyer for it.
ALTER TABLE watches ADD COLUMN buyer_paused_at timestamptz;

-- Why a negotiation is paused: by hand (user), the account's stop (stop), its
-- product's pause (product), the stop for everyone (all) or the account
-- switched off (off). NULL with paused_at set is by hand (the previous build).
ALTER TABLE negotiations ADD COLUMN pause_reason text
  CHECK (pause_reason IN ('user', 'stop', 'product', 'all', 'off'));

-- What the account is told in Telegram, written in the transaction of the
-- change and sent by the buyer's Telegram round (an outbox): a change to a
-- product's max or mode, the money caps, a switch, a stop, a cap that was hit.
CREATE TABLE buyer_notices (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  kind text NOT NULL CHECK (kind IN ('rules', 'caps', 'enabled', 'disabled', 'stopped', 'resumed',
    'all_stopped', 'all_resumed', 'product_paused', 'product_resumed', 'cap_hit')),
  data jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(data) = 'object'),
  created_at timestamptz NOT NULL,
  sent_at timestamptz
);
CREATE INDEX buyer_notices_unsent ON buyer_notices (created_at) WHERE sent_at IS NULL;

-- +goose Down

DROP TABLE buyer_notices;
ALTER TABLE negotiations DROP COLUMN pause_reason;
ALTER TABLE watches DROP COLUMN buyer_paused_at;
DROP VIEW buyer_on;
ALTER TABLE app_state DROP COLUMN buyer_stopped_by, DROP COLUMN buyer_stopped_at;
DROP TABLE buyer_switches;

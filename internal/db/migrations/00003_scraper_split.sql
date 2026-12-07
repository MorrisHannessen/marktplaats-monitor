-- The scraper is split out of the web app (#2, phase 3): scrapers claim due
-- watches and price checks from Postgres, and the web app keeps no state of
-- its own in memory, so it can run as several copies.
--
-- Everything here is added, so the previous build still runs against it. The
-- scraper lease columns (scrapers.lease_owner, lease_until) and the old app's
-- scraper row ('app') are no longer used and go in a later release.

-- +goose Up

-- A scraper claims a watch for one check: locked_by is its SCRAPER_ID,
-- locked_until when another scraper may take the watch over after a crash.
ALTER TABLE watches
  ADD COLUMN locked_by text,
  ADD COLUMN locked_until timestamptz,
  -- "Check now": the next free scraper checks this watch first, also when it
  -- is paused.
  ADD COLUMN check_requested_at timestamptz,
  -- What the last successful check found, for the settings page.
  ADD COLUMN last_fetched integer CHECK (last_fetched >= 0),
  ADD COLUMN last_new integer CHECK (last_new >= 0),
  ADD COLUMN last_queued integer CHECK (last_queued >= 0),
  ADD CONSTRAINT watches_lock_check CHECK ((locked_by IS NULL) = (locked_until IS NULL));

-- The alert sender's loop: which watches have alerts to send.
CREATE INDEX alerts_pending_idx ON alerts (watch_id) WHERE state = 'pending';

-- A running scraper says so every 30 seconds. Rows without a recent
-- heartbeat (a renamed SCRAPER_ID, the old app's 'app') do not count on the
-- dashboard.
ALTER TABLE scrapers ADD COLUMN last_heartbeat timestamptz;

-- A price check: the web app adds the job, a scraper runs the search and
-- stores the result, and the browser polls until it is done.
CREATE TABLE search_jobs (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  user_id uuid REFERENCES users ON DELETE CASCADE,
  query text NOT NULL CHECK (length(query) BETWEEN 2 AND 150),
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'running', 'done', 'failed')),
  scraper_id text,
  -- The price check as the API returns it.
  result jsonb,
  error text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  started_at timestamptz,
  finished_at timestamptz,
  CHECK ((status = 'done') = (result IS NOT NULL)),
  CHECK ((status IN ('done', 'failed')) = (finished_at IS NOT NULL)),
  CHECK ((status = 'pending') = (started_at IS NULL))
);
CREATE INDEX search_jobs_pending_idx ON search_jobs (created_at) WHERE status = 'pending';
-- One open price check per account; NULL is the owner.
CREATE UNIQUE INDEX search_jobs_open_idx ON search_jobs ((coalesce(user_id, '00000000-0000-0000-0000-000000000000')))
  WHERE status IN ('pending', 'running');
-- The limits per account; NULL is the owner.
CREATE INDEX search_jobs_user_idx ON search_jobs ((coalesce(user_id, '00000000-0000-0000-0000-000000000000')), created_at);

-- Sign-in and sign-up limits per client IP, shared by every web copy.
CREATE TABLE login_attempts (
  ip text PRIMARY KEY CHECK (ip <> ''),
  -- Failed sign-ins since the last lockout.
  failures integer NOT NULL DEFAULT 0 CHECK (failures >= 0),
  locked_until timestamptz,
  -- Accounts made in the hour from signups_since.
  signups integer NOT NULL DEFAULT 0 CHECK (signups >= 0),
  signups_since timestamptz,
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX login_attempts_updated_at_idx ON login_attempts (updated_at);

-- The state parameter of a Marktplaats account connection (OAuth), hashed,
-- so the callback may reach any web copy.
CREATE TABLE oauth_states (
  state_hash bytea PRIMARY KEY CHECK (length(state_hash) = 32),
  expires_at timestamptz NOT NULL
);

-- The ChatGPT sign-in that is waiting for the user to enter the code. The web
-- copy that started it polls OpenAI; every copy shows the code.
CREATE TABLE chatgpt_login (
  id boolean PRIMARY KEY DEFAULT true CHECK (id),
  -- Empty once the sign-in failed: error says why.
  user_code text NOT NULL,
  url text NOT NULL,
  expires_at timestamptz NOT NULL,
  error text NOT NULL DEFAULT '',
  started_at timestamptz NOT NULL DEFAULT now()
);

-- AI checks pause after a failed call (a used-up plan limit, an expired
-- sign-in) for every scraper, and the ChatGPT page shows why.
ALTER TABLE app_state
  ADD COLUMN ai_paused_until timestamptz,
  ADD COLUMN ai_last_error text NOT NULL DEFAULT '';

-- +goose Down

ALTER TABLE app_state DROP COLUMN ai_last_error, DROP COLUMN ai_paused_until;
DROP TABLE chatgpt_login;
DROP TABLE oauth_states;
DROP TABLE login_attempts;
DROP TABLE search_jobs;
ALTER TABLE scrapers DROP COLUMN last_heartbeat;
DROP INDEX alerts_pending_idx;
ALTER TABLE watches
  DROP CONSTRAINT watches_lock_check,
  DROP COLUMN last_queued,
  DROP COLUMN last_new,
  DROP COLUMN last_fetched,
  DROP COLUMN check_requested_at,
  DROP COLUMN locked_until,
  DROP COLUMN locked_by;

-- The tables of the app: everything it decides and keeps itself. What
-- Marktplaats returns (listings, sellers, searches) is in MongoDB, see
-- internal/products. These replace the SQLite tables the app creates at
-- startup today; the stores move to them in the next steps of #2.
--
-- Tables point to a listing with item_id, the Marktplaats ID ("m…" or "a…").
-- There is no foreign key to MongoDB, so code must handle an item_id that is
-- not there (yet).
--
-- IDs the app creates are uuidv7(): not guessable, and in creation order, so
-- new rows go at the end of the index and ORDER BY id is ORDER BY age.
--
-- A NULL user_id means the owner: the account that signs in with APP_USERNAME
-- and APP_PASSWORD and has no row in users.
--
-- Only the tables the app uses before the scraper is split out are here. The
-- ones for the split (search_jobs, login_attempts, oauth_states, scraper
-- heartbeats, watch leases) come with the code that uses them.

-- +goose Up

-- Accounts that signed up with an email address.
CREATE TABLE users (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  email citext NOT NULL UNIQUE CHECK (length(email) BETWEEN 3 AND 254),
  salt bytea NOT NULL,
  password_hash bytea NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);

-- The cookie holds the token; only its SHA-256 is stored.
CREATE TABLE sessions (
  token_hash bytea PRIMARY KEY CHECK (length(token_hash) = 32),
  user_id uuid REFERENCES users ON DELETE CASCADE,
  created_at timestamptz NOT NULL DEFAULT now(),
  expires_at timestamptz NOT NULL
);
CREATE INDEX sessions_user_id_idx ON sessions (user_id);
CREATE INDEX sessions_expires_at_idx ON sessions (expires_at);

-- A product watch: its settings (the Config the dashboard edits, one column
-- per field) and its schedule. revision goes up with every change, so a save
-- from a stale browser tab fails instead of undoing another tab's change.
-- Watches are archived, not deleted.
CREATE TABLE watches (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  user_id uuid REFERENCES users ON DELETE CASCADE,
  revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
  created_at timestamptz NOT NULL DEFAULT now(),
  archived_at timestamptz,

  -- search: what is sent to Marktplaats
  discovery text NOT NULL CHECK (discovery IN ('deals', 'manual')),
  query text NOT NULL CHECK (btrim(query) <> ''),
  include_reserved boolean NOT NULL,
  parent_category_id integer CHECK (parent_category_id > 0),
  category_id integer CHECK (category_id > 0),
  postcode text NOT NULL,
  distance_m integer CHECK (distance_m > 0),
  min_price_cents bigint CHECK (min_price_cents >= 0),
  max_price_cents bigint CHECK (max_price_cents >= 0),
  sort_by text NOT NULL CHECK (sort_by IN ('SORT_INDEX', 'OPTIMIZED', 'PRICE', 'LOCATION')),
  sort_order text NOT NULL CHECK (sort_order IN ('INCREASING', 'DECREASING')),
  page_limit integer NOT NULL CHECK (page_limit BETWEEN 1 AND 100),
  page_offset integer NOT NULL CHECK (page_offset BETWEEN 0 AND 5000),
  attribute_ids integer[] NOT NULL,
  attribute_keys text[] NOT NULL,
  attribute_ranges text[] NOT NULL,
  offered_since timestamptz,
  -- Free-form Marktplaats query parameters: {"name": ["value", ...]}.
  extra_params jsonb NOT NULL CHECK (jsonb_typeof(extra_params) = 'object'),

  -- monitor
  enabled boolean NOT NULL,
  interval_seconds integer NOT NULL CHECK (interval_seconds BETWEEN 60 AND 86400),
  notify_existing boolean NOT NULL,
  seller_checks boolean NOT NULL,

  -- alerts. alert_max_cents is also the target price of a price-first watch.
  alerts_enabled boolean NOT NULL,
  alert_min_cents bigint CHECK (alert_min_cents >= 0),
  alert_max_cents bigint CHECK (alert_max_cents >= 0),
  allowed_price_types text[] NOT NULL
    CHECK (cardinality(allowed_price_types) > 0 AND allowed_price_types <@ ARRAY['FIXED', 'MIN_BID']),
  include_keywords text[] NOT NULL,
  exclude_keywords text[] NOT NULL,
  exclude_reserved boolean NOT NULL,
  exclude_promoted boolean NOT NULL,
  notify_price_drop boolean NOT NULL,
  min_price_drop_cents bigint NOT NULL CHECK (min_price_drop_cents >= 0),
  max_alert_age_minutes integer NOT NULL CHECK (max_alert_age_minutes BETWEEN 1 AND 10080),

  -- seller message drafts
  message_mode text NOT NULL CHECK (message_mode IN ('off', 'drafts')),
  message_template text NOT NULL,
  -- Only checked for drafts, as the app does: with drafts off it is kept as typed.
  message_max_age_minutes integer NOT NULL,

  -- schedule
  next_poll_at timestamptz NOT NULL DEFAULT now(),
  last_success_at timestamptz,
  last_error text NOT NULL DEFAULT '',

  CHECK (category_id IS NULL OR parent_category_id IS NOT NULL),
  CHECK (distance_m IS NULL OR postcode <> ''),
  CHECK (min_price_cents <= max_price_cents),
  CHECK (alert_min_cents <= alert_max_cents),
  CHECK (message_mode = 'off' OR message_max_age_minutes BETWEEN 1 AND 10080)
);
CREATE INDEX watches_user_id_idx ON watches (user_id);

-- What each watch's own searches saw: one row per watch and listing. The
-- price is the one this watch last saw, which the price-drop and target
-- alerts compare against; the shared listing document in MongoDB may already
-- hold a newer price that another watch saw first. alert_anchor_cents is the
-- first price seen, then the price of each queued alert: the reference for
-- the next price drop.
CREATE TABLE watch_listings (
  watch_id uuid NOT NULL REFERENCES watches ON DELETE CASCADE,
  item_id text NOT NULL,
  first_seen_at timestamptz NOT NULL,
  last_seen_at timestamptz NOT NULL,
  price_cents bigint,
  price_type text NOT NULL,
  -- From this watch's postcode, so another watch can see another distance.
  distance_m integer,
  alert_anchor_cents bigint,
  PRIMARY KEY (watch_id, item_id)
);
-- No CHECK that last_seen_at is not before first_seen_at, here or in
-- watch_deals: the times come from the clock of whichever process saw the
-- listing, and one running behind must not fail the whole cycle.
-- The products list: newest first.
CREATE INDEX watch_listings_first_seen_idx ON watch_listings (watch_id, first_seen_at DESC, item_id);

-- The deal list, per watch and search settings (search_key, the SHA-256 of
-- the query sent to Marktplaats), so changing a watch's search starts a fresh
-- list. A listing gets a row in watch_listings first.
CREATE TABLE watch_deals (
  watch_id uuid NOT NULL,
  search_key text NOT NULL CHECK (search_key ~ '^[0-9a-f]{64}$'),
  item_id text NOT NULL,
  first_seen_at timestamptz NOT NULL,
  last_seen_at timestamptz NOT NULL,
  -- Lowest fixed price seen under these settings.
  best_price_cents bigint CHECK (best_price_cents > 0),
  saved_at timestamptz,
  saved_reason text NOT NULL DEFAULT '',
  PRIMARY KEY (watch_id, search_key, item_id),
  FOREIGN KEY (watch_id, item_id) REFERENCES watch_listings ON DELETE CASCADE,
  CHECK ((saved_at IS NULL) = (saved_reason = ''))
);
-- Loading the deal list: recently seen first.
CREATE INDEX watch_deals_recent_idx ON watch_deals (watch_id, search_key, last_seen_at DESC, item_id);
CREATE INDEX watch_deals_listing_idx ON watch_deals (watch_id, item_id);

-- One row per watch and search settings, written by the first cycle with
-- those settings. That cycle sends no alerts: it is the baseline. A
-- price-first watch rotates through six search windows (discovery_turn).
CREATE TABLE watch_searches (
  watch_id uuid NOT NULL REFERENCES watches ON DELETE CASCADE,
  search_key text NOT NULL CHECK (search_key ~ '^[0-9a-f]{64}$'),
  baseline_at timestamptz NOT NULL,
  discovery_turn integer NOT NULL DEFAULT 0 CHECK (discovery_turn BETWEEN 0 AND 5),
  PRIMARY KEY (watch_id, search_key)
);

-- Alerts waiting to be sent to Telegram, and the ones that were. event_key is
-- "new:<item>", "drop:<item>:<price>" or "target:<item>:<price>", so a
-- repeated cycle cannot queue the same alert twice. Price and price type are
-- the ones that triggered the alert; the sender cancels an alert that no
-- longer matches the watch.
CREATE TABLE alerts (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  watch_id uuid NOT NULL,
  item_id text NOT NULL,
  kind text NOT NULL CHECK (kind IN ('new', 'drop', 'target')),
  event_key text NOT NULL,
  search_key text NOT NULL CHECK (search_key ~ '^[0-9a-f]{64}$'),
  price_cents bigint,
  price_type text NOT NULL,
  state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'sent', 'cancelled')),
  created_at timestamptz NOT NULL DEFAULT now(),
  finished_at timestamptz,
  UNIQUE (watch_id, event_key),
  FOREIGN KEY (watch_id, item_id) REFERENCES watch_listings ON DELETE CASCADE,
  CHECK (event_key = kind || ':' || item_id OR starts_with(event_key, kind || ':' || item_id || ':')),
  CHECK ((state = 'pending') = (finished_at IS NULL))
);
-- Pending alerts in order, and the counts on the dashboard.
CREATE INDEX alerts_watch_state_idx ON alerts (watch_id, state, created_at);
CREATE INDEX alerts_listing_idx ON alerts (watch_id, item_id);

-- Messages to sellers, drafted for the user to send. One per listing, for
-- whichever watch found it first. watch_revision is the watch's revision
-- when the draft was made.
CREATE TABLE seller_messages (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  watch_id uuid NOT NULL REFERENCES watches ON DELETE CASCADE,
  item_id text NOT NULL UNIQUE,
  title text NOT NULL,
  url text NOT NULL,
  body text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  expires_at timestamptz NOT NULL,
  state text NOT NULL DEFAULT 'draft' CHECK (state IN ('draft', 'cancelled')),
  reason text NOT NULL DEFAULT '',
  watch_revision bigint NOT NULL,
  CHECK (expires_at > created_at)
);
CREATE INDEX seller_messages_watch_idx ON seller_messages (watch_id, id);

-- Our fingerprint (dHash) of each listing photo, to find other sellers'
-- listings that use the same photo. Kept for 180 days after last seen.
CREATE TABLE listing_photos (
  item_id text NOT NULL,
  dhash bigint NOT NULL,
  -- NULL when the search did not say who the seller is.
  seller_id bigint,
  seen_at timestamptz NOT NULL,
  PRIMARY KEY (item_id, dhash)
);
CREATE INDEX listing_photos_seen_at_idx ON listing_photos (seen_at);

-- The result of comparing a listing's photos with listing_photos. The rest of
-- the listing check (description, views, ...) is Marktplaats data and is in
-- the listing's details in MongoDB.
CREATE TABLE photo_checks (
  item_id text PRIMARY KEY,
  photos_checked integer NOT NULL CHECK (photos_checked >= 0),
  matched_item_ids text[] NOT NULL,
  checked_at timestamptz NOT NULL
);

-- The AI scam check of a listing, at the price it had then.
CREATE TABLE ai_checks (
  item_id text PRIMARY KEY,
  percent integer NOT NULL CHECK (percent BETWEEN 0 AND 100),
  verdict text NOT NULL CHECK (verdict IN ('likely_scam', 'suspicious', 'looks_normal')),
  summary text NOT NULL,
  reasons text[] NOT NULL,
  odd_details text[] NOT NULL,
  ai_written boolean NOT NULL,
  price_cents bigint,
  -- Whether the listing page and the seller profile were known.
  complete boolean NOT NULL,
  model text NOT NULL,
  checked_at timestamptz NOT NULL
);
-- "Checks today" on the ChatGPT page.
CREATE INDEX ai_checks_checked_at_idx ON ai_checks (checked_at);

-- One row per scraper: whatever calls marktplaats.nl from one IP address.
-- Requests from one address are spaced (next_request_at); a lease keeps two
-- processes with the same ID from searching at once; a block (403 or 429)
-- stops the scraper until someone resumes it. Until the scraper is split out,
-- the app is the only one.
CREATE TABLE scrapers (
  id text PRIMARY KEY CHECK (id <> ''),
  next_request_at timestamptz,
  lease_owner text,
  lease_until timestamptz,
  failures integer NOT NULL DEFAULT 0 CHECK (failures >= 0),
  blocked_reason text NOT NULL DEFAULT '',
  last_error text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  CHECK ((lease_owner IS NULL) = (lease_until IS NULL))
);

-- The connections below belong to the whole app, as they do today: one row
-- each at most (id is always true).

-- The Telegram bot that sends the alerts. Without a row, the app uses
-- TELEGRAM_BOT_TOKEN and TELEGRAM_CHAT_ID.
CREATE TABLE telegram_credentials (
  id boolean PRIMARY KEY DEFAULT true CHECK (id),
  bot_token text NOT NULL,
  chat_id text NOT NULL
);

-- The ChatGPT sign-in used for the AI scam check.
CREATE TABLE chatgpt_auth (
  id boolean PRIMARY KEY DEFAULT true CHECK (id),
  access_token text NOT NULL CHECK (access_token <> ''),
  refresh_token text NOT NULL,
  id_token text NOT NULL DEFAULT '',
  account_id text NOT NULL,
  email text NOT NULL DEFAULT '',
  plan text NOT NULL DEFAULT '',
  expires_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now()
);

-- The Marktplaats account connected through the official API. secret holds
-- its tokens, encrypted by the app.
CREATE TABLE marktplaats_account (
  id boolean PRIMARY KEY DEFAULT true CHECK (id),
  account_id text NOT NULL CHECK (account_id ~ '^[0-9]+$'),
  name text NOT NULL,
  secret bytea NOT NULL,
  expires_at timestamptz NOT NULL
);

-- App-wide switches that are not settings of one watch.
CREATE TABLE app_state (
  id boolean PRIMARY KEY DEFAULT true CHECK (id),
  -- Telegram asked us to wait (429) until then before sending again.
  telegram_retry_at timestamptz,
  -- No new seller message drafts while paused.
  messaging_paused boolean NOT NULL DEFAULT false
);
INSERT INTO app_state DEFAULT VALUES;

-- +goose Down
DROP TABLE app_state;
DROP TABLE marktplaats_account;
DROP TABLE chatgpt_auth;
DROP TABLE telegram_credentials;
DROP TABLE scrapers;
DROP TABLE ai_checks;
DROP TABLE photo_checks;
DROP TABLE listing_photos;
DROP TABLE seller_messages;
DROP TABLE alerts;
DROP TABLE watch_searches;
DROP TABLE watch_deals;
DROP TABLE watch_listings;
DROP TABLE watches;
DROP TABLE sessions;
DROP TABLE users;

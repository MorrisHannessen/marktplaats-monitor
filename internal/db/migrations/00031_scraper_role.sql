-- The scrapers get a database role of their own (#137). They parse pages that
-- sellers control, so a hole in one must not reach the Marktplaats session, the
-- Telegram, OpenAI and Marktplaats credentials, or the accounts. The role is
-- created by the db-users service (config/postgres-init/02-scraper.sql), as only
-- the superuser may create roles; this grants it exactly what a scraper's queries
-- touch and nothing else, and no default privileges: a new table stays closed to
-- it until a migration grants it. TestScraperPrivileges holds the list.
--
-- The scrapers' own copy of the OpenAI key is sealed with SCRAPER_ENCRYPTION_KEY,
-- which opens nothing else; the web app writes it. It may be NULL: the previous
-- build saves only api_key_sealed.
--
-- The previous build still runs on this: it doesn't use the role or the column.

-- +goose Up

-- On a server with the app's role, the scrapers' role must be there before this
-- runs, or the grants would be skipped without anyone noticing. A test database
-- without either still migrates.
-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'monitor_app')
     AND NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'monitor_scraper') THEN
    RAISE EXCEPTION 'the role monitor_scraper is missing: run the db-users service first (docs/OPERATIONS.md)';
  END IF;
END
$$;
-- +goose StatementEnd

ALTER TABLE ai_credentials ADD COLUMN api_key_scraper_sealed bytea;

-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'monitor_scraper') THEN
    EXECUTE format('GRANT CONNECT ON DATABASE %I TO monitor_scraper', current_database());
    GRANT USAGE ON SCHEMA public TO monitor_scraper;
    -- CheckSchemas reads the version goose applied.
    GRANT USAGE ON SCHEMA goose TO monitor_scraper;
    GRANT SELECT ON goose.db_version TO monitor_scraper;

    -- Its own row, and the others' to share a wait (scrapers.sql).
    GRANT SELECT, INSERT, UPDATE ON scrapers TO monitor_scraper;
    -- The products it checks: it claims and finishes them, but never makes,
    -- changes or deletes one.
    GRANT SELECT ON watches TO monitor_scraper;
    GRANT UPDATE (locked_by, locked_until, check_requested_at, next_poll_at, last_error,
      last_success_at, last_fetched, last_new, last_queued) ON watches TO monitor_scraper;
    GRANT SELECT, INSERT, UPDATE ON watch_searches, watch_listings, watch_deals TO monitor_scraper;
    -- Alerts: it adds them as pending, and cancels one whose listing is gone
    -- (FinishAlert). Only the columns its queries supply, so it can't add one
    -- already sent.
    GRANT SELECT ON alerts TO monitor_scraper;
    GRANT INSERT (watch_id, item_id, kind, event_key, search_key, price_cents, price_type, created_at) ON alerts TO monitor_scraper;
    GRANT UPDATE (state, finished_at) ON alerts TO monitor_scraper;
    -- Drafts for a seller (messages.sql): it adds them, unless drafting is
    -- paused; ON CONFLICT (item_id) reads only that column.
    GRANT INSERT (watch_id, item_id, title, url, body, created_at, expires_at, watch_revision),
      SELECT (item_id) ON seller_messages TO monitor_scraper;
    GRANT SELECT ON deal_rules, skipped_sellers TO monitor_scraper;
    -- Price checks: it takes and finishes them.
    GRANT SELECT ON search_jobs TO monitor_scraper;
    GRANT UPDATE (status, scraper_id, started_at, result, error, finished_at) ON search_jobs TO monitor_scraper;
    -- The scam checks.
    GRANT SELECT, INSERT, UPDATE, DELETE ON listing_photos TO monitor_scraper;
    GRANT SELECT, INSERT, UPDATE ON photo_checks, ai_checks TO monitor_scraper;
    -- Only the scam check's own spending: the policy below hides the buyer's.
    GRANT SELECT, INSERT, UPDATE ON ai_usage TO monitor_scraper;
    GRANT SELECT (openai_model, openai_paused_until, openai_pause_reason, openai_last_error, messaging_paused) ON app_state TO monitor_scraper;
    GRANT UPDATE (openai_paused_until, openai_pause_reason, openai_last_error) ON app_state TO monitor_scraper;
    GRANT SELECT (api_key_scraper_sealed) ON ai_credentials TO monitor_scraper;
    -- Only whether an account is blocked or deleted.
    GRANT SELECT (id, blocked_at, deleted_at) ON users TO monitor_scraper;
  END IF;
END
$$;
-- +goose StatementEnd

-- The scam check's rows of ai_usage are the only ones the scrapers' role sees
-- or writes; every other role sees all of them, as before. The owner
-- (monitor_migrate) isn't subject to it.
ALTER TABLE ai_usage ENABLE ROW LEVEL SECURITY;
CREATE POLICY scrapers_spend_only_on_scam ON ai_usage
  USING (current_user <> 'monitor_scraper' OR purpose = 'scam')
  WITH CHECK (current_user <> 'monitor_scraper' OR purpose = 'scam');

-- +goose Down

DROP POLICY scrapers_spend_only_on_scam ON ai_usage;
ALTER TABLE ai_usage DISABLE ROW LEVEL SECURITY;

-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'monitor_scraper') THEN
    -- A table's privileges go with its column privileges.
    REVOKE ALL ON ALL TABLES IN SCHEMA public FROM monitor_scraper;
    REVOKE SELECT ON goose.db_version FROM monitor_scraper;
    REVOKE USAGE ON SCHEMA goose, public FROM monitor_scraper;
    EXECUTE format('REVOKE CONNECT ON DATABASE %I FROM monitor_scraper', current_database());
  END IF;
END
$$;
-- +goose StatementEnd

ALTER TABLE ai_credentials DROP COLUMN api_key_scraper_sealed;

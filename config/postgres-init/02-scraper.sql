-- The scrapers' role (#137). It runs on a new postgres-data volume after
-- 01-roles.sql, and on every start through the db-users service, as the
-- superuser: an existing volume gets the role from there, since monitor_migrate
-- may not create roles. Running it again only sets the password again.
--
-- The postgres service doesn't get the password, so adding it changes nothing
-- there and the first deploy doesn't recreate the database: on a new volume the
-- role starts without one, and db-users, which runs before migrate, sets it.
--
-- monitor_scraper may sign in to the monitor database and nothing else. What it
-- may read and write there, only what a scraper's queries touch, is granted by a
-- migration (00031_scraper_role.sql), not here.
\set ON_ERROR_STOP on
-- Compose refuses to start db-users without POSTGRES_SCRAPER_PASSWORD.
\getenv scraper_password POSTGRES_SCRAPER_PASSWORD
SELECT NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'monitor_scraper') AS missing \gset
\if :missing
  CREATE ROLE monitor_scraper LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE;
\endif
ALTER ROLE monitor_scraper WITH LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE;
\if :{?scraper_password}
  ALTER ROLE monitor_scraper WITH PASSWORD :'scraper_password';
\endif
-- Also here, so a login made again can sign in before the next migration.
GRANT CONNECT ON DATABASE monitor TO monitor_scraper;

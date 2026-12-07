-- Runs once, when the postgres-data volume is empty. Creates the two roles of
-- the monitor database; neither is a superuser or can reach another database.
--
-- monitor_migrate is used only by the one-shot migrate service. It owns the
-- database, so goose can create and change tables there.
--
-- monitor_app is used by the app. It can read and write the rows of every table
-- monitor_migrate creates in public, but cannot create, alter or drop tables,
-- and may only read which migrations goose applied.
\getenv migrate_password POSTGRES_MIGRATE_PASSWORD
\getenv app_password POSTGRES_APP_PASSWORD
CREATE ROLE monitor_migrate LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE PASSWORD :'migrate_password';
CREATE ROLE monitor_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE PASSWORD :'app_password';
-- A migration that would wait longer than this for a lock the running app holds
-- fails instead of stalling every query queued behind it.
ALTER ROLE monitor_migrate SET lock_timeout = '10s';
CREATE DATABASE monitor OWNER monitor_migrate;
REVOKE ALL ON DATABASE monitor FROM PUBLIC;
GRANT CONNECT ON DATABASE monitor TO monitor_app;
-- Every database lets PUBLIC connect and create temporary tables by default.
-- Without this, both roles could sign in to postgres, and monitor_migrate could
-- drop the monitor database from there.
REVOKE CONNECT, TEMPORARY ON DATABASE postgres, template1 FROM PUBLIC;

\connect monitor
-- public belongs to the database owner (pg_database_owner), so monitor_migrate
-- may create tables in it; nobody else may.
REVOKE ALL ON SCHEMA public FROM PUBLIC;
GRANT USAGE ON SCHEMA public TO monitor_app;
ALTER DEFAULT PRIVILEGES FOR ROLE monitor_migrate IN SCHEMA public
  GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO monitor_app;
ALTER DEFAULT PRIVILEGES FOR ROLE monitor_migrate IN SCHEMA public
  GRANT USAGE, SELECT ON SEQUENCES TO monitor_app;

-- goose keeps its version table here, outside public, so the app can check the
-- version but not change it.
CREATE SCHEMA goose AUTHORIZATION monitor_migrate;
GRANT USAGE ON SCHEMA goose TO monitor_app;
ALTER DEFAULT PRIVILEGES FOR ROLE monitor_migrate IN SCHEMA goose
  GRANT SELECT ON TABLES TO monitor_app;

-- The registered OAuth clients nobody has used yet (#110): the total cap on
-- registrations counts them, and the cleanup in the outbox loop deletes them
-- after a day, in batches. Before, every registration read the whole table.
-- Registrations are limited to 100 an hour per IPv4 address or IPv6 /48 and
-- 1,000 unused in all (00017's comment says 10 an hour; that was changed).
--
-- Additive. Built concurrently: a flood of registrations, what #110 is
-- about, may have made the table large already (see README.md).

-- +goose NO TRANSACTION
-- +goose Up
SET lock_timeout = '5min';
DROP INDEX CONCURRENTLY IF EXISTS oauth_clients_unused_idx;
CREATE INDEX CONCURRENTLY oauth_clients_unused_idx ON oauth_clients (created_at) WHERE kind = 'registered' AND last_used_at IS NULL;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS oauth_clients_unused_idx;

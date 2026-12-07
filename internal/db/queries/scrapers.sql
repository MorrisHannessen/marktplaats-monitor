-- name: EnsureScraper :exec
-- Registers a scraper, or says it is running again.
INSERT INTO scrapers (id, last_heartbeat) VALUES ($1, now())
ON CONFLICT (id) DO UPDATE SET last_heartbeat = excluded.last_heartbeat;

-- name: ScraperHeartbeat :exec
UPDATE scrapers SET last_heartbeat = now() WHERE id = $1;

-- name: GetScraper :one
SELECT * FROM scrapers WHERE id = $1;

-- name: TakeRequestSlot :execrows
-- Takes the scraper's next request slot when it is due and the scraper is not
-- stopped; no row means one of those is not the case.
UPDATE scrapers SET next_request_at = sqlc.arg(next_request_at)::timestamptz
WHERE id = @id
  AND (next_request_at IS NULL OR next_request_at <= sqlc.arg(now)::timestamptz)
  AND blocked_reason = '';

-- name: SharedScraperStatus :one
-- The scrapers that work (@working, see ScraperDuty; they run: a heartbeat in
-- the last two minutes, by the database's clock, which every process shares)
-- together, as the watches see them: the earliest moment one that is not
-- stopped may search again (the epoch for now), and a stop reason when every
-- one is stopped, or none runs. The scrapers that stand by do not count: they
-- search nothing, so they say nothing about when the next search comes.
SELECT
  coalesce(min(coalesce(next_request_at, 'epoch')) FILTER (WHERE blocked_reason = ''), 'epoch')::timestamptz AS next_request_at,
  (CASE WHEN count(*) = 0 THEN 'no scraper is running; start the scraper service'
        WHEN bool_and(blocked_reason <> '') THEN string_agg(DISTINCT blocked_reason, '; ')
        ELSE '' END)::text AS blocked_reason,
  coalesce(string_agg(DISTINCT nullif(last_error, ''), '; '), '')::text AS last_error,
  coalesce(max(failures), 0)::integer AS failures
FROM scrapers
WHERE last_heartbeat > now() - interval '2 minutes' AND id = ANY(sqlc.arg(working)::text[]);

-- name: SetScraperEgress :exec
-- The address the scraper searches from (00020_scraper_egress.sql).
UPDATE scrapers SET egress = @egress WHERE id = @id;

-- name: BlockScraper :exec
-- Stops the scraper, and every other one that searches from the same
-- address: Marktplaats refused that address.
UPDATE scrapers AS t SET blocked_reason = @reason, last_error = @reason
WHERE t.id = @id OR t.egress = (SELECT s.egress FROM scrapers s WHERE s.id = @id);

-- name: ScraperFailed :exec
-- Makes the scraper wait until @next_request_at, and every other one that
-- searches from the same address: a wait one of them already has that is
-- longer stays.
UPDATE scrapers AS t SET last_error = @last_error, failures = t.failures + 1,
  next_request_at = greatest(coalesce(t.next_request_at, sqlc.arg(next_request_at)::timestamptz), sqlc.arg(next_request_at)::timestamptz)
WHERE t.id = @id OR t.egress = (SELECT s.egress FROM scrapers s WHERE s.id = @id);

-- name: ScraperSucceeded :exec
UPDATE scrapers SET last_error = '', failures = 0 WHERE id = @id;

-- name: ResumeScrapers :exec
-- Clears every scraper's stop reason; the waits they were given stay.
UPDATE scrapers SET blocked_reason = '', last_error = '' WHERE blocked_reason <> '' OR last_error <> '';

-- name: ScraperDuty :one
-- What decides which scrapers work: how many watches are switched on (a
-- blocked account's watches wait, so they do not count), and the scrapers
-- that run (a heartbeat in the last two minutes), in the order they get the
-- work. A stopped one is among them: it keeps its place until it is resumed.
SELECT
  (SELECT count(*) FROM watches c
   WHERE c.archived_at IS NULL AND c.enabled
     AND NOT EXISTS (SELECT FROM users u WHERE u.id = c.user_id AND u.blocked_at IS NOT NULL))::integer AS watches,
  coalesce((SELECT array_agg(s.id ORDER BY s.id) FROM scrapers s
   WHERE s.last_heartbeat > now() - interval '2 minutes'), '{}')::text[] AS running;

-- name: AdminScrapers :many
-- The scrapers the admin page shows: every one that ran in the last week,
-- and what it searches for now: the watch it is checking, or else the price
-- check it runs.
SELECT s.id, s.next_request_at, s.failures, s.blocked_reason, s.last_error, s.last_heartbeat,
  coalesce(s.last_heartbeat > now() - interval '2 minutes', false)::boolean AS alive,
  coalesce(
    (SELECT c.query FROM watches c
     WHERE c.locked_by = s.id AND c.locked_until > sqlc.arg(now)::timestamptz
     ORDER BY c.locked_until DESC LIMIT 1),
    (SELECT j.query FROM search_jobs j
     WHERE j.scraper_id = s.id AND j.status = 'running' AND j.started_at > sqlc.arg(running_since)::timestamptz
     ORDER BY j.started_at DESC LIMIT 1),
    '')::text AS searching
FROM scrapers s
WHERE s.last_heartbeat > now() - interval '7 days'
ORDER BY s.id;

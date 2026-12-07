-- name: InsertSearchJob :one
INSERT INTO search_jobs (user_id, query, bids, created_at) VALUES (@user_id, @query, @bids, @created_at) RETURNING id;

-- name: OpenSearchJobs :one
-- How many price checks of one account are waiting or running. The coalesce
-- matches the index, until user_id becomes NOT NULL.
SELECT count(*) FROM search_jobs
WHERE coalesce(user_id, '00000000-0000-0000-0000-000000000000'::uuid) = coalesce(sqlc.narg(user_id)::uuid, '00000000-0000-0000-0000-000000000000'::uuid) AND status IN ('pending', 'running');

-- name: RecentSearchJobs :one
-- How many price checks one account started since @since.
SELECT count(*) FROM search_jobs
WHERE coalesce(user_id, '00000000-0000-0000-0000-000000000000'::uuid) = coalesce(sqlc.narg(user_id)::uuid, '00000000-0000-0000-0000-000000000000'::uuid) AND created_at > @since;

-- name: GetSearchJob :one
SELECT * FROM search_jobs WHERE id = @id AND user_id = @user_id;

-- name: ExpireSearchJobs :exec
-- Fails the price checks that no scraper started, or finished, in time, so
-- the browser stops waiting for them. A running one is timed from its start.
UPDATE search_jobs SET status = 'failed', error = @error, finished_at = sqlc.arg(now)::timestamptz, started_at = coalesce(started_at, sqlc.arg(now)::timestamptz)
WHERE status = 'pending' AND created_at <= @pending_before
   OR status = 'running' AND started_at <= sqlc.arg(running_before)::timestamptz;

-- name: DeleteOldSearchJobs :exec
DELETE FROM search_jobs WHERE created_at < @before;

-- name: PendingSearchJobs :one
-- Whether a price check is waiting for a scraper: it goes before the watches.
-- ClaimSearchJob's rule: a blocked or deleted account's price check never runs.
-- A block or delete fails the open ones; this holds one a request that was
-- under way at that moment started, until it expires.
SELECT EXISTS (
  SELECT FROM search_jobs p WHERE p.status = 'pending' AND p.created_at > @since
    AND NOT EXISTS (SELECT FROM users u WHERE u.id = p.user_id AND (u.blocked_at IS NOT NULL OR u.deleted_at IS NOT NULL)));

-- name: ClaimSearchJob :one
UPDATE search_jobs j SET status = 'running', scraper_id = @scraper_id, started_at = @now
WHERE j.id = (
  SELECT p.id FROM search_jobs p WHERE p.status = 'pending' AND p.created_at > @since
    AND NOT EXISTS (SELECT FROM users u WHERE u.id = p.user_id AND (u.blocked_at IS NOT NULL OR u.deleted_at IS NOT NULL))
  ORDER BY p.created_at LIMIT 1
  FOR UPDATE SKIP LOCKED)
RETURNING j.id, j.query, j.bids;

-- name: FinishSearchJob :exec
UPDATE search_jobs SET status = @status, result = @result, error = @error, finished_at = @now
WHERE id = @id AND status = 'running';

-- name: UpdateSearchJobResult :execrows
-- A finished price check with the bids the scraper read since. A check
-- deleted meanwhile (forget-seller, retention) stays deleted.
UPDATE search_jobs SET result = @result WHERE id = @id AND status = 'done';

-- name: AdminOpenSearchJobs :many
-- The price checks a scraper runs or still can take, for the admin page:
-- the running ones first, then the waiting ones, oldest first. Ones that
-- are about to be failed (ExpireSearchJobs) are left out, and so are the
-- waiting ones no scraper takes (ClaimSearchJob's rule).
SELECT j.id, j.query, coalesce(u.email, '')::text AS email, coalesce(j.scraper_id, '')::text AS scraper_id,
  (j.status = 'running')::boolean AS running
FROM search_jobs j
LEFT JOIN users u ON u.id = j.user_id
WHERE j.status = 'running' AND j.started_at > sqlc.arg(running_since)::timestamptz
   OR j.status = 'pending' AND j.created_at > sqlc.arg(pending_since)::timestamptz
     AND u.blocked_at IS NULL AND u.deleted_at IS NULL
ORDER BY (j.status = 'running') DESC, j.created_at, j.id;

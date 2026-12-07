-- name: GetWatch :one
SELECT * FROM watches WHERE id = $1;

-- name: WatchOwner :one
-- The account of a watch (NULL until make-admin claims the old owner login's
-- watches) and whether it is archived.
SELECT user_id, (archived_at IS NOT NULL)::boolean AS archived FROM watches WHERE id = $1;

-- name: UserWatches :many
-- The watches of one account that are not archived.
SELECT * FROM watches WHERE user_id = @user_id AND archived_at IS NULL ORDER BY id;

-- name: WatchIsActive :one
SELECT EXISTS (SELECT FROM watches WHERE id = $1 AND archived_at IS NULL);

-- name: CountActiveWatches :one
SELECT count(*) FROM watches WHERE archived_at IS NULL;

-- name: CountUserWatches :one
SELECT count(*) FROM watches WHERE user_id = $1 AND archived_at IS NULL;

-- name: InsertWatch :one
-- A new watch joins the back of the line: due just after the watch that
-- waits least. With nothing waiting it is due at the
-- epoch, so it is checked at once (the API then reports 0; otherwise the time
-- of the watch before it, in the past). Due at the epoch always, it went
-- before every waiting watch, so an account that swapped its product every
-- minute took every search (#105).
INSERT INTO watches (
  user_id, discovery, query, include_reserved, parent_category_id, category_id, postcode, distance_m,
  min_price_cents, max_price_cents, sort_by, sort_order, page_limit, page_offset,
  attribute_ids, attribute_keys, attribute_ranges, offered_since, extra_params,
  enabled, interval_seconds, notify_existing, seller_checks,
  alerts_enabled, alert_min_cents, alert_max_cents, allowed_price_types, include_keywords, exclude_keywords,
  exclude_reserved, exclude_promoted, notify_price_drop, min_price_drop_cents, max_alert_age_minutes,
  message_mode, message_template, message_max_age_minutes, next_poll_at
) VALUES (
  @user_id, @discovery, @query, @include_reserved, @parent_category_id, @category_id, @postcode, @distance_m,
  @min_price_cents, @max_price_cents, @sort_by, @sort_order, @page_limit, @page_offset,
  @attribute_ids, @attribute_keys, @attribute_ranges, @offered_since, @extra_params,
  @enabled, @interval_seconds, @notify_existing, @seller_checks,
  @alerts_enabled, @alert_min_cents, @alert_max_cents, @allowed_price_types, @include_keywords, @exclude_keywords,
  @exclude_reserved, @exclude_promoted, @notify_price_drop, @min_price_drop_cents, @max_alert_age_minutes,
  @message_mode, @message_template, @message_max_age_minutes,
  coalesce((SELECT max(w.next_poll_at) + interval '1 microsecond' FROM watches w
            WHERE w.archived_at IS NULL AND w.enabled AND w.next_poll_at <= clock_timestamp()), 'epoch')
)
RETURNING id;

-- name: UpdateWatchSettings :execrows
-- Saves new settings unless another save got there first (revision) or the
-- watch was archived. A watch that is turned on joins the back of the line,
-- like a new one: paused or archived long ago, it would go first (#105).
UPDATE watches AS cw SET
  discovery = @discovery, query = @query, include_reserved = @include_reserved,
  parent_category_id = @parent_category_id, category_id = @category_id, postcode = @postcode,
  distance_m = @distance_m, min_price_cents = @min_price_cents, max_price_cents = @max_price_cents,
  sort_by = @sort_by, sort_order = @sort_order, page_limit = @page_limit, page_offset = @page_offset,
  attribute_ids = @attribute_ids, attribute_keys = @attribute_keys, attribute_ranges = @attribute_ranges,
  offered_since = @offered_since, extra_params = @extra_params,
  enabled = @enabled, interval_seconds = @interval_seconds, notify_existing = @notify_existing,
  seller_checks = @seller_checks,
  alerts_enabled = @alerts_enabled, alert_min_cents = @alert_min_cents, alert_max_cents = @alert_max_cents,
  allowed_price_types = @allowed_price_types, include_keywords = @include_keywords,
  exclude_keywords = @exclude_keywords, exclude_reserved = @exclude_reserved,
  exclude_promoted = @exclude_promoted, notify_price_drop = @notify_price_drop,
  min_price_drop_cents = @min_price_drop_cents, max_alert_age_minutes = @max_alert_age_minutes,
  message_mode = @message_mode, message_template = @message_template,
  message_max_age_minutes = @message_max_age_minutes,
  -- A requested check that has not started yet is cancelled.
  check_requested_at = NULL,
  next_poll_at = CASE WHEN NOT cw.enabled AND @enabled::boolean THEN greatest(cw.next_poll_at, coalesce(
    (SELECT max(w.next_poll_at) + interval '1 microsecond' FROM watches w
     WHERE w.archived_at IS NULL AND w.enabled AND w.next_poll_at <= clock_timestamp()), 'epoch'))
    ELSE cw.next_poll_at END,
  revision = cw.revision + 1
WHERE cw.id = @id AND cw.revision = @revision AND cw.archived_at IS NULL;

-- name: ArchiveWatch :execrows
-- Archiving also switches the Koopregels off, paying without a yes too, so an
-- archived product never keeps the account's spend cap in use (00025; a
-- version of config.BuyRules that moves these fields must change this too).
UPDATE watches SET archived_at = now(), enabled = false, check_requested_at = NULL, revision = revision + 1,
  buy_rules = buy_rules || '{"mode": "off", "pay_without_yes": false}'::jsonb, buy_rules_revision = buy_rules_revision + 1
WHERE id = @id AND revision = @revision AND archived_at IS NULL;

-- name: RestoreWatch :execrows
-- Its Koopregels stay off, also when an older build archived it without
-- switching them off (ArchiveWatch). A restored watch that was due earlier
-- joins the back of the line, like a new one (#105).
UPDATE watches AS r SET archived_at = NULL, revision = r.revision + 1,
  buy_rules = r.buy_rules || '{"mode": "off", "pay_without_yes": false}'::jsonb, buy_rules_revision = r.buy_rules_revision + 1,
  next_poll_at = greatest(r.next_poll_at, coalesce((SELECT max(w.next_poll_at) + interval '1 microsecond' FROM watches w
    WHERE w.archived_at IS NULL AND w.enabled AND w.next_poll_at <= clock_timestamp()), 'epoch'))
WHERE r.id = @id AND r.revision = @revision AND r.archived_at IS NOT NULL;

-- name: PickWatch :one
-- The line's times are the database's clock_timestamp(), the same clock for
-- every web copy and scraper, and not the start of a transaction that may
-- have waited for a lock (#121); clock replaces it in tests only (Store.Clock).
-- The watch a scraper checks next, locked until the claim's transaction ends:
-- with prefer_requested a requested check first, otherwise the watch that has
-- been due longest (requested ones included), so "check now" cannot crowd out
-- the schedule. With only_watch it picks that watch alone (the once command)
-- when it is due, also when it is paused. A blocked account's watches wait,
-- their settings as they are, until it is unblocked.
SELECT c.id, (c.check_requested_at IS NOT NULL)::boolean AS requested FROM watches c
WHERE c.archived_at IS NULL
  AND (c.locked_until IS NULL OR c.locked_until <= coalesce(sqlc.narg(clock)::timestamptz, clock_timestamp()))
  AND NOT EXISTS (SELECT FROM users u WHERE u.id = c.user_id AND u.blocked_at IS NOT NULL)
  AND CASE WHEN sqlc.narg(only_watch)::uuid IS NULL
    THEN c.check_requested_at IS NOT NULL OR c.enabled AND c.next_poll_at <= coalesce(sqlc.narg(clock)::timestamptz, clock_timestamp())
    ELSE c.id = sqlc.narg(only_watch)::uuid AND (c.check_requested_at IS NOT NULL OR c.next_poll_at <= coalesce(sqlc.narg(clock)::timestamptz, clock_timestamp())) END
ORDER BY CASE WHEN sqlc.arg(prefer_requested)::boolean THEN c.check_requested_at END NULLS LAST, c.next_poll_at, c.id
LIMIT 1
FOR UPDATE SKIP LOCKED;

-- name: ClaimWatch :one
-- Claims the watch PickWatch picked for one check. The next poll moves on at
-- once, so a check that crashes is not retried straight away. Its times,
-- like every time of the line, are the database's clock_timestamp() (#121): the claim is
-- the locked_until it returns.
UPDATE watches
SET locked_by = sqlc.arg(scraper_id)::text, locked_until = coalesce(sqlc.narg(clock)::timestamptz, clock_timestamp()) + make_interval(secs => sqlc.arg(lease_seconds)::float8), check_requested_at = NULL,
    next_poll_at = coalesce(sqlc.narg(clock)::timestamptz, clock_timestamp()) + (interval_seconds * interval '1 second')
WHERE id = @id
RETURNING *;

-- name: LockClaimedWatch :one
-- The revision of a watch this claim (scraper and lease) still holds, locked
-- until the results of its check are saved: a settings change waits for them,
-- and one that came first makes them stale.
SELECT revision FROM watches
WHERE id = @id AND locked_by = sqlc.arg(scraper_id)::text AND locked_until = sqlc.arg(locked_until)::timestamptz
  AND archived_at IS NULL
FOR UPDATE;

-- name: FinishWatch :exec
-- Lets go of a watch, unless another claim took it over meanwhile.
UPDATE watches SET locked_by = NULL, locked_until = NULL
WHERE id = @id AND locked_by = sqlc.arg(scraper_id)::text AND locked_until = sqlc.arg(locked_until)::timestamptz;

-- name: WatchDue :one
-- Whether a scraper has a watch to check now: PickWatch's rule.
SELECT EXISTS (
  SELECT FROM watches c
  WHERE c.archived_at IS NULL AND (c.locked_until IS NULL OR c.locked_until <= coalesce(sqlc.narg(clock)::timestamptz, clock_timestamp()))
    AND (c.check_requested_at IS NOT NULL OR c.enabled AND c.next_poll_at <= coalesce(sqlc.narg(clock)::timestamptz, clock_timestamp()))
    AND NOT EXISTS (SELECT FROM users u WHERE u.id = c.user_id AND u.blocked_at IS NOT NULL));

-- name: LockWatchLimits :exec
-- Serializes the checks of the watch limits and the changes of a role: held
-- until the transaction ends.
SELECT pg_advisory_xact_lock(7166560001);

-- name: SendingAlertsWatch :one
-- The revision of a watch whose alerts are being sent, shared-locked while one
-- goes out: a settings save waits for it. No row means alerts are off or the
-- watch is archived.
SELECT revision FROM watches WHERE id = @id AND alerts_enabled AND archived_at IS NULL FOR SHARE;

-- name: RequestCheck :execrows
-- "Check now": the next free scraper checks this watch first. No row means it
-- is archived, a check is already waiting or a scraper is checking it now.
UPDATE watches SET check_requested_at = clock_timestamp()
WHERE id = @id AND archived_at IS NULL AND check_requested_at IS NULL
  AND (locked_until IS NULL OR locked_until <= clock_timestamp());

-- name: SetWatchError :exec
UPDATE watches SET last_error = @last_error WHERE id = @id;

-- name: WatchSucceeded :exec
UPDATE watches SET last_success_at = @at, last_error = '', last_fetched = @fetched, last_new = @new, last_queued = @queued
WHERE id = @id;

-- name: ClearWatchErrors :exec
UPDATE watches SET last_error = '' WHERE last_error <> '';

-- name: WatchStatus :one
SELECT
  (SELECT count(*) FROM watch_listings l WHERE l.watch_id = w.id) AS products,
  (SELECT count(*) FROM alerts a WHERE a.watch_id = w.id AND a.state = 'pending') AS pending_alerts,
  (SELECT count(*) FROM alerts a WHERE a.watch_id = w.id AND a.state = 'sent') AS sent_alerts,
  w.next_poll_at, w.last_success_at, w.last_error, w.locked_until, w.check_requested_at,
  w.last_fetched, w.last_new, w.last_queued, st.telegram_retry_at
FROM watches w, app_state st
WHERE w.id = @watch_id;

-- name: AdminWatchSearches :many
-- What the scrapers search for, for the admin page: the watches that aren't
-- archived, with whose they are. The one being checked comes first, then a
-- requested check, then the ones that are on by when they are due, then the
-- paused ones and those of a blocked account.
SELECT c.id, c.query, coalesce(u.email, '')::text AS email, c.next_poll_at,
  (c.enabled AND u.blocked_at IS NULL)::boolean AS active,
  (c.check_requested_at IS NOT NULL AND u.blocked_at IS NULL)::boolean AS requested,
  (CASE WHEN c.locked_until > sqlc.arg(now)::timestamptz THEN c.locked_by ELSE '' END)::text AS checking_by,
  count(*) OVER () AS total
FROM watches c
LEFT JOIN users u ON u.id = c.user_id
WHERE c.archived_at IS NULL
ORDER BY (c.locked_until > sqlc.arg(now)::timestamptz) IS NOT TRUE,
  (c.check_requested_at IS NOT NULL AND u.blocked_at IS NULL) IS NOT TRUE,
  (c.enabled AND u.blocked_at IS NULL) IS NOT TRUE,
  c.next_poll_at, c.id
LIMIT sqlc.arg(max_rows)::integer;

-- name: WatchLastSuccess :one
-- When the watch's last check finished, for the deal cache's key (#111).
SELECT last_success_at FROM watches WHERE id = @id;

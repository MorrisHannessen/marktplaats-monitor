-- name: CurrentDealRules :one
-- The rules that hold: the newest save. uuidv7 IDs sort by time.
SELECT id, rules FROM deal_rules ORDER BY id DESC LIMIT 1;

-- name: DealRulesHistory :many
-- The last saves, newest first, with who saved them.
SELECT r.id, r.rules, r.saved_at, coalesce(u.email, '')::text AS email
FROM deal_rules r LEFT JOIN users u ON u.id = r.saved_by
ORDER BY r.id DESC
LIMIT sqlc.arg(row_limit)::integer;

-- name: InsertDealRules :one
INSERT INTO deal_rules (rules, saved_by) VALUES (@rules, @saved_by) RETURNING id;

-- name: LockDealRules :exec
-- One save at a time: the check that nobody saved in between and the save
-- hold this lock.
SELECT pg_advisory_xact_lock(hashtext('deal_rules'));

-- name: DealRulesProducts :many
-- The products the rules can be tried on: every one that isn't archived,
-- with its owner and how many listings it saw in the last 7 days.
SELECT w.id, w.query, w.enabled, coalesce(u.email, '')::text AS email,
  (SELECT count(*) FROM watch_deals d WHERE d.watch_id = w.id AND d.last_seen_at > sqlc.arg(since)::timestamptz)::integer AS listings
FROM watches w LEFT JOIN users u ON u.id = w.user_id
WHERE w.archived_at IS NULL
ORDER BY listings DESC, w.created_at;

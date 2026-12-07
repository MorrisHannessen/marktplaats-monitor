-- name: WatchBuyRules :one
-- A product's rules and their revision, when it belongs to owner and is not
-- archived.
SELECT buy_rules, buy_rules_revision FROM watches
WHERE id = @id AND user_id = sqlc.arg(owner)::uuid AND archived_at IS NULL;

-- name: SaveWatchBuyRules :execrows
-- Saves a product's rules unless another save got there first (revision), or
-- the product was archived or isn't owner's.
UPDATE watches SET buy_rules = @buy_rules, buy_rules_revision = buy_rules_revision + 1
WHERE id = @id AND user_id = sqlc.arg(owner)::uuid AND buy_rules_revision = @revision AND archived_at IS NULL;

-- name: BuyerAccount :one
SELECT settings, own, revision FROM buyer_accounts WHERE user_id = @user_id;

-- name: InsertBuyerAccount :execrows
-- An account's first save; 0 rows when another save got there first.
INSERT INTO buyer_accounts (user_id, settings, own) VALUES (@user_id, @settings, @own)
ON CONFLICT (user_id) DO NOTHING;

-- name: UpdateBuyerAccount :execrows
-- Saves an account's rules unless another save got there first (revision).
UPDATE buyer_accounts SET settings = @settings, own = @own, revision = revision + 1, updated_at = now()
WHERE user_id = @user_id AND revision = @revision;

-- name: ProductsPayingWithoutYes :many
-- The products of an account that may pay without a yes, archived ones
-- included. It reads a path in the rules' JSON: a version of config.BuyRules
-- that moves pay_without_yes must change this query too.
SELECT id, query FROM watches
WHERE user_id = @user_id AND buy_rules->'pay_without_yes' = 'true'::jsonb
ORDER BY created_at, id;

-- name: LockBuyerAdmin :one
-- Whether the account may still save Koopregels: an admin, not deleted or
-- blocked. The row stays share-locked until the transaction ends, so a
-- demotion, which updates it, waits for the save or the save sees it.
SELECT (role = 'admin' AND deleted_at IS NULL AND blocked_at IS NULL)::boolean AS admin
FROM users WHERE id = @id
FOR SHARE;

-- name: BuyRulesOffForUser :exec
-- Switches the Koopregels off, paying included, on every product of an
-- account, archived ones too (an older build archived without this): a
-- deleted account keeps nothing on. A version of config.BuyRules that moves
-- these fields must change this too.
UPDATE watches SET buy_rules = buy_rules || '{"mode": "off", "pay_without_yes": false}'::jsonb, buy_rules_revision = buy_rules_revision + 1
WHERE user_id = @user_id;

-- name: LockBuyRules :exec
-- One Koopregels save per account at a time, so the spend-cap rule holds
-- between a product and its account: held until the transaction ends.
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(user_id)::uuid::text, 7166560007));

-- name: LockWatchBuyRules :one
-- A product's rules, locked until the transaction ends, when it belongs to
-- owner and is not archived (#79: a dry run's start).
SELECT buy_rules FROM watches
WHERE id = @id AND user_id = sqlc.arg(owner)::uuid AND archived_at IS NULL
FOR SHARE;

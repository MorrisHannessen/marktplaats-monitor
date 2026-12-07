-- name: PhotoChecks :many
SELECT * FROM photo_checks WHERE item_id = ANY(@item_ids::text[]);

-- name: SavePhotoCheck :exec
-- Not for a seller who objected meanwhile (skipped_sellers): a check that
-- started before forget-seller doesn't write their data back.
INSERT INTO photo_checks (item_id, photos_checked, matched_item_ids, checked_at)
SELECT @item_id::text, @photos_checked::integer, @matched_item_ids::text[], @checked_at::timestamptz
WHERE NOT EXISTS (SELECT FROM skipped_sellers WHERE seller_id = sqlc.narg(seller_id)::bigint)
ON CONFLICT (item_id) DO UPDATE SET
  photos_checked = excluded.photos_checked, matched_item_ids = excluded.matched_item_ids, checked_at = excluded.checked_at;

-- name: AIChecks :many
SELECT * FROM ai_checks WHERE item_id = ANY(@item_ids::text[]);

-- name: SaveAICheck :exec
-- Not for a seller who objected meanwhile, like SavePhotoCheck.
INSERT INTO ai_checks (item_id, percent, verdict, summary, reasons, odd_details, ai_written, price_cents, complete, model, checked_at)
SELECT @item_id::text, @percent::integer, @verdict::text, @summary::text, @reasons::text[], @odd_details::text[], @ai_written::boolean,
  sqlc.narg(price_cents)::bigint, @complete::boolean, @model::text, @checked_at::timestamptz
WHERE NOT EXISTS (SELECT FROM skipped_sellers WHERE seller_id = sqlc.narg(seller_id)::bigint)
ON CONFLICT (item_id) DO UPDATE SET
  percent = excluded.percent, verdict = excluded.verdict, summary = excluded.summary, reasons = excluded.reasons,
  odd_details = excluded.odd_details, ai_written = excluded.ai_written, price_cents = excluded.price_cents,
  complete = excluded.complete, model = excluded.model, checked_at = excluded.checked_at;

-- name: AICheckStats :one
-- For the AI card: checks since a moment, and the last one
-- (the Unix epoch when there is none).
SELECT count(*) FILTER (WHERE checked_at >= @since) AS checks_since,
  coalesce(max(checked_at), 'epoch')::timestamptz AS last_checked_at
FROM ai_checks;

-- name: DeletePhotosSeenBefore :exec
DELETE FROM listing_photos WHERE seen_at < @before;

-- name: OtherListingPhotos :many
-- Every remembered photo of other listings, most recently seen first.
SELECT * FROM listing_photos WHERE item_id <> @item_id ORDER BY seen_at DESC;

-- name: SaveListingPhoto :exec
-- Not for a seller who objected meanwhile, like SavePhotoCheck.
INSERT INTO listing_photos (item_id, dhash, seller_id, seen_at)
SELECT @item_id::text, @dhash::bigint, sqlc.narg(seller_id)::bigint, @seen_at::timestamptz
WHERE NOT EXISTS (SELECT FROM skipped_sellers WHERE seller_id = sqlc.narg(seller_id)::bigint)
ON CONFLICT (item_id, dhash) DO UPDATE SET seen_at = excluded.seen_at;

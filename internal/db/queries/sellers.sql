-- name: SkippedSellers :many
-- Which of these sellers objected, so scrapers drop their listings.
SELECT seller_id FROM skipped_sellers WHERE seller_id = ANY(@seller_ids::bigint[]);

-- name: SkipSeller :exec
INSERT INTO skipped_sellers (seller_id, added_at) VALUES (@seller_id, @added_at)
ON CONFLICT (seller_id) DO NOTHING;

-- name: KeptSavedAmong :many
-- Which of these listings retention keeps: saved deals that a watch has seen
-- since @saved_before.
SELECT DISTINCT d.item_id FROM watch_deals d
JOIN watch_listings wl ON wl.watch_id = d.watch_id AND wl.item_id = d.item_id
WHERE d.saved_at IS NOT NULL AND d.item_id = ANY(@item_ids::text[]) AND wl.last_seen_at >= @saved_before;

-- name: PhotoItemsOfSeller :many
SELECT DISTINCT item_id FROM listing_photos WHERE seller_id = @seller_id;

-- name: SellerOfPhotoItem :one
-- The seller of a listing whose photos we fingerprinted, for forget-seller
-- when MongoDB no longer has the listing.
SELECT seller_id FROM listing_photos WHERE item_id = @item_id AND seller_id IS NOT NULL LIMIT 1;

-- name: PruneWatchListings :execrows
-- Rows of listings no watch has seen since @before, except saved deals seen
-- since @saved_before. Their deals and alerts go with them (ON DELETE
-- CASCADE).
DELETE FROM watch_listings wl
WHERE wl.item_id = ANY(@item_ids::text[]) AND wl.last_seen_at < @before
  AND (wl.last_seen_at < @saved_before
    OR NOT EXISTS (SELECT FROM watch_deals d WHERE d.watch_id = wl.watch_id AND d.item_id = wl.item_id AND d.saved_at IS NOT NULL));

-- name: PruneAIChecks :execrows
DELETE FROM ai_checks WHERE item_id = ANY(@item_ids::text[]) AND checked_at < @before;

-- name: PrunePhotoChecks :execrows
DELETE FROM photo_checks WHERE item_id = ANY(@item_ids::text[]) AND checked_at < @before;

-- name: PruneSellerMessages :execrows
DELETE FROM seller_messages WHERE item_id = ANY(@item_ids::text[]) AND created_at < @before;

-- name: ForgetWatchListings :execrows
-- Everything about these listings, saved deals too: their seller objected.
DELETE FROM watch_listings WHERE item_id = ANY(@item_ids::text[]);

-- name: ForgetAIChecks :execrows
DELETE FROM ai_checks WHERE item_id = ANY(@item_ids::text[]);

-- name: ForgetPhotoChecks :execrows
DELETE FROM photo_checks WHERE item_id = ANY(@item_ids::text[]);

-- name: ForgetSellerMessages :execrows
DELETE FROM seller_messages WHERE item_id = ANY(@item_ids::text[]);

-- name: ForgetListingPhotos :execrows
DELETE FROM listing_photos WHERE seller_id = @seller_id OR item_id = ANY(@item_ids::text[]);

-- name: ForgetPhotoMatches :execrows
-- Other listings' photo checks that matched one of these listings.
UPDATE photo_checks SET matched_item_ids = ARRAY(SELECT m FROM unnest(matched_item_ids) AS m WHERE m <> ALL(@item_ids::text[]))
WHERE matched_item_ids && @item_ids::text[];

-- name: ForgetSearchJobs :execrows
-- Price checks whose result lists one of the seller's listings, with an
-- amount (items) or without (unpriced).
DELETE FROM search_jobs
WHERE result IS NOT NULL
  AND jsonb_path_exists(result, '$.groups[*].items[*] ? (@.seller.id == $seller)', jsonb_build_object('seller', @seller_id::bigint))
   OR result IS NOT NULL
  AND jsonb_path_exists(result, '$.groups[*].unpriced[*] ? (@.seller.id == $seller)', jsonb_build_object('seller', @seller_id::bigint));

-- name: PruneSearchJobs :execrows
-- Price checks, with the listings and sellers in their result, older than
-- @before. Starting a price check deletes them too (DeleteOldSearchJobs);
-- this is for when nobody starts one for a while.
DELETE FROM search_jobs WHERE created_at < @before;

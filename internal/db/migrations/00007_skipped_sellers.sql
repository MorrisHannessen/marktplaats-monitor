-- Sellers who objected to us keeping their data (AVG article 21). The
-- forget-seller command deletes what we have about a seller and adds them
-- here; scrapers then drop their listings from every search before storing
-- anything. Only the Marktplaats seller ID is kept, nothing else about them.
--
-- The previous build ignores this table, so it is safe for a rollback: that
-- build just doesn't skip anyone.

-- +goose Up

CREATE TABLE skipped_sellers (
  seller_id bigint PRIMARY KEY CHECK (seller_id > 0),
  added_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down

DROP TABLE skipped_sellers;

-- A price check that wants the bids of its bid listings: after the price, the
-- scraper reads their listing pages. Only the price checker page and agents
-- ask for them; the price check of a new product doesn't, as nothing there
-- shows bids.
--
-- The previous build still runs on this: it adds a column with a default,
-- and a check that build starts reads no bids.

-- +goose Up

ALTER TABLE search_jobs ADD COLUMN bids boolean NOT NULL DEFAULT false;

-- +goose Down

ALTER TABLE search_jobs DROP COLUMN bids;

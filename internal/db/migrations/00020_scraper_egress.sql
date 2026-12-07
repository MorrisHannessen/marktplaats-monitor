-- Which address a scraper searches from: its proxy (scheme://host:port,
-- without the user name and password) or "direct" for the server's own. Since
-- several scrapers run, a refusal or a wait one of them gets from Marktplaats
-- holds for every scraper with the same address: it is that address
-- Marktplaats refused, not the scraper.
--
-- The previous build still runs on this: it adds a column with a default, and
-- a scraper of that build counts as "direct".

-- +goose Up

ALTER TABLE scrapers ADD COLUMN egress text NOT NULL DEFAULT 'direct';

-- +goose Down

ALTER TABLE scrapers DROP COLUMN egress;

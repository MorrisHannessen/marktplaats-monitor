package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/products"
)

// After a price check's result is stored, the scraper reads the bids of its
// bid listings from their pages and stores the result again; the page shows
// them as they come (.impeccable/mockups/prijscheck-bieden-schets.html).

// ListingBidsAge is how long bids read from a listing page are reused by
// later price checks, instead of reading the page again.
const ListingBidsAge = 6 * time.Hour

// BidsGiveUp is how long after its price a check may wait for its bids. The
// scraper needs a little over a minute for them; one that stopped halfway
// (a restart) leaves the check waiting, and readers then stop waiting.
const BidsGiveUp = 5 * time.Minute

// PriceCheckWaiting says whether a price check is waiting for a scraper.
func (s *Store) PriceCheckWaiting(ctx context.Context, now time.Time) (bool, error) {
	return s.Queries.PendingSearchJobs(ctx, now.Add(-PriceCheckClaimWindow))
}

// UpdatePriceCheck stores a finished price check's result again, with the
// bids read since. It returns ErrPriceCheckNotFound when the check is gone:
// deleted for a seller who objected, or for its age.
func (s *Store) UpdatePriceCheck(ctx context.Context, id string, result any) error {
	b, err := json.Marshal(result)
	if err != nil {
		return err
	}
	n, err := s.Queries.UpdateSearchJobResult(ctx, db.UpdateSearchJobResultParams{ID: id, Result: b})
	if err == nil && n == 0 {
		return ErrPriceCheckNotFound
	}
	return err
}

// SaveListingBids keeps the bids a listing page showed, with the listing in
// MongoDB, for the next price checks. A listing that is gone (its seller
// objected) gets nothing back.
func (s *Store) SaveListingBids(ctx context.Context, itemID string, bids []marktplaats.Bid, checkedAt time.Time) error {
	points := make([]products.BidPoint, 0, len(bids))
	for _, b := range bids {
		points = append(points, products.BidPoint{Cents: b.Cents, At: b.At})
	}
	err := s.Mongo.SetListingBids(ctx, itemID, products.ListingBids{Bids: points, CheckedAt: checkedAt})
	if errors.Is(err, products.ErrNotFound) {
		return nil
	}
	return err
}

// RecentListingBids returns the bids read since since of the listings in ids
// that have them, keyed by item ID.
func (s *Store) RecentListingBids(ctx context.Context, ids []string, since time.Time) (map[string][]marktplaats.Bid, error) {
	found, err := s.Mongo.FindListingBids(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := map[string][]marktplaats.Bid{}
	for id, read := range found {
		if read.CheckedAt.Before(since) {
			continue
		}
		bids := make([]marktplaats.Bid, 0, len(read.Bids))
		for _, b := range read.Bids {
			bids = append(bids, marktplaats.Bid{Cents: b.Cents, At: b.At})
		}
		out[id] = bids
	}
	return out, nil
}

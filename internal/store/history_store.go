package store

import (
	"context"
	"time"
	_ "time/tzdata" // the days of the price history are Dutch days on any server

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/deals"
	"marktplaats-monitor/internal/i18n"
)

var amsterdam = func() *time.Location {
	location, err := time.LoadLocation("Europe/Amsterdam")
	if err != nil {
		panic(err) // time/tzdata is embedded
	}
	return location
}()

// PriceHistory is the price history of this watch under cfg's search settings
// over the last days calendar days in Amsterdam; see deals.PriceHistory. It
// charts what the dashboard's overview picks from, saved or not, and long
// after it was fresh. Like LoadDeals it reads at most the DealEvaluationLimit
// most recently seen listings.
func (s *Store) PriceHistory(ctx context.Context, cfg config.Config, now time.Time, days int) (deals.History, error) {
	listings, err := s.historyListings(ctx, cfg, now, deals.HistoryStart(now, amsterdam, days))
	if err != nil {
		return deals.History{}, err
	}
	return deals.PriceHistory(listings, now, amsterdam, days), nil
}

// RecentEvents is every change of the last days calendar days in Amsterdam,
// newest first, for the dashboard's week line; see deals.RecentEvents.
func (s *Store) RecentEvents(ctx context.Context, cfg config.Config, now time.Time, days int) ([]deals.HistoryEvent, error) {
	start := deals.HistoryStart(now, amsterdam, days)
	listings, err := s.historyListings(ctx, cfg, now, start)
	if err != nil {
		return nil, err
	}
	return deals.RecentEvents(listings, start, now), nil
}

// historyListings reads the listings seen since since, as PriceHistory and
// RecentEvents chart and count them.
func (s *Store) historyListings(ctx context.Context, cfg config.Config, now, since time.Time) ([]deals.HistoryListing, error) {
	if s.WatchID == "" {
		return nil, nil
	}
	rows, err := s.Queries.DealHistory(ctx, db.DealHistoryParams{
		WatchID: s.WatchID, SearchKey: cfg.Search.Key(), Since: since, RowLimit: DealEvaluationLimit + 1,
	})
	if err != nil {
		return nil, err
	}
	dealRows := make([]db.LoadDealsRow, 0, len(rows))
	for _, row := range rows {
		dealRows = append(dealRows, db.LoadDealsRow(row)) // the same columns as LoadDeals
	}
	list, _, err := s.dealsFrom(ctx, dealRows)
	if err != nil {
		return nil, err
	}
	deals.AssessDeals(list, cfg, now, i18n.Default)
	charted, saved := []deals.Deal{}, []deals.Deal{}
	for _, d := range list {
		p := d.Product
		// Reserved listings stay out whatever the search shows, as in the
		// overview's picks, so a reserved listing is never "Laagste nu".
		if !d.Facts.Eligible || d.Facts.ProductMismatch || d.Bid != nil || !deals.Priced(p, cfg.DealRules()) || p.Reserved || p.Promoted {
			continue
		}
		if d.SavedAtMS > 0 {
			saved = append(saved, d)
		} else {
			charted = append(charted, d)
		}
	}
	// The listing page, seller and AI checks are made for saved deals (see
	// SavedDealsToCheck), so only those are worth loading; the others keep
	// the scam score of their search data.
	if err = s.WithChecks(ctx, saved, i18n.Default); err != nil {
		return nil, err
	}
	charted = append(charted, saved...)
	ids := make([]string, 0, len(charted))
	for _, d := range charted {
		ids = append(ids, d.Product.ID)
	}
	prices, err := s.Mongo.FindPriceHistories(ctx, ids)
	if err != nil {
		return nil, err
	}
	listings := make([]deals.HistoryListing, 0, len(charted))
	for _, d := range charted {
		l := deals.HistoryListing{
			ItemID: d.Product.ID, Title: d.Product.Title, City: d.Product.City,
			// Milliseconds, as in MongoDB's price history.
			FirstSeen: time.UnixMilli(d.FirstSeenMS), LastSeen: time.UnixMilli(d.LastSeenMS), PriceCents: *d.Product.PriceCents,
			Saved: d.SavedAtMS > 0, Stale: d.Stale, LikelyScam: d.Scam.Level == "likely",
		}
		for _, p := range prices[d.Product.ID] {
			// The history keeps the price of every price type, and "Bieden"
			// and the like come with 0: never an asking price.
			if p.PriceCents > 0 {
				l.Prices = append(l.Prices, deals.PricePoint{Cents: p.PriceCents, At: p.SeenAt})
			}
		}
		listings = append(listings, l)
	}
	return listings, nil
}

package store

import (
	"context"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/deals"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/scam"
)

// SellerCheckCandidates lists pending alerts first, then fresh saved deals,
// that are missing a listing check, a recent seller check or, when the AI check
// is on, an AI verdict for their current price.
func (s *Store) SellerCheckCandidates(ctx context.Context, cfg config.Config, now time.Time, ai bool) ([]marktplaats.Product, error) {
	alerts, err := s.PendingOrdered(cfg.Search.SmartDeals())
	if err != nil {
		return nil, err
	}
	candidates := make([]marktplaats.Product, 0, len(alerts)+marktplaats.SellerChecksPerCycle)
	for _, a := range alerts {
		candidates = append(candidates, a.Current)
	}
	if s.WatchID != "" {
		rows, err := s.Queries.SavedDealsToCheck(ctx, db.SavedDealsToCheckParams{WatchID: s.WatchID, SearchKey: cfg.Search.Key(), Since: now.Add(-deals.Freshness(cfg.DealRules()))})
		if err != nil {
			return nil, err
		}
		ids := make([]string, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.ItemID)
		}
		found, err := s.loadProducts(ctx, ids, true)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if p, ok := found[row.ItemID]; ok {
				candidates = append(candidates, withWatchView(p, row.PriceCents, row.PriceType, row.DistanceM))
			}
		}
	}
	checks, _, err := s.checksFor(ctx, candidates)
	if err != nil {
		return nil, err
	}
	out, seen := []marktplaats.Product{}, map[string]bool{}
	for _, p := range candidates {
		if seen[p.ID] || len(out) == marktplaats.SellerChecksPerCycle {
			continue
		}
		seen[p.ID] = true
		c := checks[p.ID]
		listing := c.listing != nil
		seller := c.seller != nil && c.seller.CheckedMS >= now.Add(-marktplaats.SellerCheckTTL).UnixMilli()
		judge := ai && scam.NeedsAICheck(p, c.ai, listing && (p.Seller.ID <= 0 || seller))
		if !listing || p.Seller.ID > 0 && !seller || judge {
			out = append(out, p)
		}
	}
	return out, nil
}

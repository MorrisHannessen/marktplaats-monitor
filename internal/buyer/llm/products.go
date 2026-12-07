package llm

import (
	"context"
	"time"

	"marktplaats-monitor/internal/buyer/agent"
	"marktplaats-monitor/internal/buyer/guard"
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/store"
)

// DealProducts reads a negotiation's product from its watch's deals: the
// scam check and the price evidence, as the deals page shows them.
type DealProducts struct {
	Store *store.Store
	Now   func() time.Time
}

func (d DealProducts) Product(ctx context.Context, s agent.Situation) (Product, bool, error) {
	now := time.Now()
	if d.Now != nil {
		now = d.Now()
	}
	ws := d.Store.ForWatch(s.Claim.WatchID)
	cfg, _, err := ws.LoadSettings(config.DefaultConfig())
	if err != nil {
		return Product{}, false, err
	}
	deal, found, err := ws.Deal(ctx, cfg, now, s.Claim.ItemID, i18n.NL)
	if err != nil || !found {
		return Product{}, false, err
	}
	p := Product{Scam: guard.Scam{Known: deal.Scam.Level != "", Level: deal.Scam.Level, Percent: deal.Scam.Percent},
		DistanceMeters: deal.Product.DistanceMeters}
	ev := &FactsEvidence{UsualAskingCents: deal.MedianCents}
	switch {
	case deal.GoodDeal:
		ev.DealVerdict = "good_deal"
	case deal.AtTarget:
		ev.DealVerdict = "at_target"
	case deal.Stale:
		ev.DealVerdict = "stale"
	}
	if deal.Bid != nil && ev.UsualAskingCents == nil {
		ev.UsualAskingCents = deal.Bid.FixedMedianCents
	}
	if ev.UsualAskingCents != nil || ev.DealVerdict != "" {
		p.Evidence = ev
	}
	return p, true, nil
}

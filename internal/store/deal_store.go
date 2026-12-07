package store

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/deals"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/scam"
)

const DealEvaluationLimit = 5000

// Change the window, not the saved search identity or its quiet baseline. One
// request is made per cycle. Successful cycles rotate newest / cheap page 1 /
// newest / cheap page 2 / newest / cheap page 3. Failures retry the same window.
// With the deal rules' cheapest rounds off, every cycle is newest first.
func (s *Store) DiscoverySearch(c config.Config) (marktplaats.SearchConfig, error) {
	cfg := c.Search
	if !cfg.SmartDeals() {
		return cfg, nil
	}
	if !c.DealRules().CheapestRounds {
		cfg.Offset, cfg.SortBy, cfg.SortOrder = 0, "SORT_INDEX", "DECREASING"
		return cfg, nil
	}
	var turn int
	if s.WatchID != "" {
		search, err := s.Queries.GetWatchSearch(context.Background(), db.GetWatchSearchParams{WatchID: s.WatchID, SearchKey: cfg.Key()})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return cfg, err
		}
		turn = int(search.DiscoveryTurn)
	}
	out := cfg
	out.Offset = 0
	out.SortBy, out.SortOrder = "SORT_INDEX", "DECREASING"
	if turn%2 == 1 {
		out.SortBy, out.SortOrder = "PRICE", "INCREASING"
		out.Offset = ((turn / 2) % 3) * out.Limit
		// Broad newest searches retain miscategorised bundles. For a plain PS5
		// watch, cheap sweeps use the observed console category so low-priced
		// game/case adverts do not consume the entire result window. Explicit
		// category choices and accessory searches are never overridden.
		query := marktplaats.ListingText(cfg.Query)
		if deals.ConsoleFamily(query) == "ps5" && !deals.RequestsRelatedProduct(query) && cfg.ParentCategoryID == nil && cfg.CategoryID == nil {
			parent, child := 356, 2954
			out.ParentCategoryID, out.CategoryID = &parent, &child
		}
	}
	return out, nil
}

// LoadDeals reads the deal list of this watch under cfg's search settings:
// what Postgres keeps per watch, and the listing summaries from MongoDB.
// Deals whose listing MongoDB does not have are left out. The checks behind
// the scam score are not loaded; see WithChecks.
func (s *Store) LoadDeals(ctx context.Context, q *db.Queries, cfg config.Config, now time.Time) ([]deals.Deal, bool, error) {
	if s.WatchID == "" {
		return []deals.Deal{}, false, nil
	}
	rows, err := q.LoadDeals(ctx, db.LoadDealsParams{WatchID: s.WatchID, SearchKey: cfg.Search.Key(), Since: now.Add(-deals.ComparisonWindow), RowLimit: DealEvaluationLimit + 1})
	if err != nil {
		return nil, false, err
	}
	return s.dealsFrom(ctx, rows)
}

// dealsFrom turns deal rows, at most DealEvaluationLimit+1 of them, into deals
// with their listing summaries from MongoDB, and says whether rows were left
// out to keep to the limit.
func (s *Store) dealsFrom(ctx context.Context, rows []db.LoadDealsRow) ([]deals.Deal, bool, error) {
	truncated := len(rows) > DealEvaluationLimit
	if truncated {
		rows = rows[:DealEvaluationLimit]
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ItemID)
	}
	found, err := s.loadProducts(ctx, ids, false)
	if err != nil {
		return nil, false, err
	}
	list := make([]deals.Deal, 0, len(rows))
	for _, row := range rows {
		p, ok := found[row.ItemID]
		if !ok {
			continue
		}
		list = append(list, deals.Deal{
			Product: withWatchView(p, row.PriceCents, row.PriceType, row.DistanceM), FirstSeenMS: row.FirstSeenAt.UnixMilli(),
			LastSeenMS: row.LastSeenAt.UnixMilli(), BestPrice: row.BestPriceCents, SavedAtMS: unixMS(row.SavedAt), SavedReason: row.SavedReason,
		})
	}
	return list, truncated, nil
}

// Observations, shortlist decisions, outbox and cursor commit together. Ranking
// uses the entire batch, so the upstream order cannot change the result.
func (s *Store) recordDeals(ctx context.Context, q *db.Queries, found []marktplaats.Product, cfg config.Config, now time.Time) (map[string]deals.Deal, error) {
	key := cfg.Search.Key()
	for _, p := range found {
		var price *int64
		if deals.Priced(p, cfg.DealRules()) {
			price = p.PriceCents
		}
		if err := q.UpsertWatchDeal(ctx, db.UpsertWatchDealParams{WatchID: s.WatchID, SearchKey: key, ItemID: p.ID, SeenAt: now, BestPriceCents: price}); err != nil {
			return nil, err
		}
	}
	result, err := s.saveAssessedDeals(ctx, q, cfg, now)
	if err != nil {
		return nil, err
	}
	if cfg.Search.SmartDeals() {
		err = q.AdvanceDiscovery(ctx, db.AdvanceDiscoveryParams{WatchID: s.WatchID, SearchKey: key, BaselineAt: now})
	}
	return result, err
}

func (s *Store) saveAssessedDeals(ctx context.Context, q *db.Queries, cfg config.Config, now time.Time) (map[string]deals.Deal, error) {
	key := cfg.Search.Key()
	list, _, err := s.LoadDeals(ctx, q, cfg, now)
	if err != nil {
		return nil, err
	}
	deals.AssessDeals(list, cfg, now, i18n.Default) // only the prices and flags are kept
	result := make(map[string]deals.Deal, len(list))
	for _, d := range list {
		if d.SavedAtMS == 0 && (d.AtTarget || d.GoodDeal) {
			d.SavedAtMS = now.UnixMilli()
			d.SavedReason = "At least 15% below comparable asking prices when saved"
			if d.AtTarget {
				d.SavedReason = "At or below your alert price when saved"
			}
			err = q.SaveDeal(ctx, db.SaveDealParams{WatchID: s.WatchID, SearchKey: key, ItemID: d.Product.ID, SavedAt: &now, SavedReason: d.SavedReason})
			if err != nil {
				return nil, err
			}
		}
		result[d.Product.ID] = d
	}
	return result, err
}

type DealsView struct {
	Items      []deals.Deal `json:"items"`
	Total      int          `json:"total"`
	Saved      int          `json:"saved"`
	Review     int          `json:"review"`
	Bids       int          `json:"bids"` // the bid listings in reach the saved view shows after the saved deals; Saved doesn't count them
	AtTarget   int          `json:"at_target"`
	Offset     int          `json:"offset"`
	HasMore    bool         `json:"has_more"`
	Truncated  bool         `json:"truncated"`
	AssessedMS int64        `json:"assessed_ms"`
	// Market, of the overview only: what the dashboard's ruler shows. See
	// marketOf.
	Market []MarketListing `json:"market,omitempty"`
	// Rules are the deal rules the dashboard draws with: the good-deal
	// stretch and Biedkans.
	Rules ViewRules `json:"rules"`
}

// ViewRules are the deal rules a browser needs.
type ViewRules struct {
	GoodDealPercent    int `json:"good_deal_percent"`
	TooGoodPercent     int `json:"too_good_percent"`
	FreshMinutes       int `json:"fresh_minutes"`
	ChanceDays         int `json:"chance_days"`
	ChanceOfferPercent int `json:"chance_offer_percent"`
	ChanceFloorPercent int `json:"chance_floor_percent"`
}

func viewRules(r config.DealRules) ViewRules {
	return ViewRules{r.GoodDealPercent, r.TooGoodPercent, r.FreshMinutes, r.ChanceDays, r.ChanceOfferPercent, r.ChanceFloorPercent}
}

// MarketListing is one listing on the dashboard's ruler.
type MarketListing struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	URL         string `json:"url"`
	City        string `json:"city"`
	PriceCents  int64  `json:"price_cents"`
	FirstSeenMS int64  `json:"first_seen_ms"`
	// Scam is the listing's check when it found something, so the dashboard
	// warns on every listing it shows, not only on the picks it got.
	Scam *scam.ScamCheck `json:"scam,omitempty"`
}

// marketLimit is how many listings the ruler gets at most, cheapest first.
const marketLimit = 300

// marketOf is the market around the overview's best pick, best: the listings
// that are on sale now at a fixed price and compare with it, as its median
// does (deals.AssessDeals), cheapest first. Likely scams, reserved and promoted
// listings stay off the ruler, like they stay out of the picks. Saved listings
// are judged with their listing, seller and AI checks, as the picks are (the
// others only have their search data, as everywhere), so a scam the dashboard
// leaves out never shows as the ruler's cheapest.
func (s *Store) marketOf(ctx context.Context, list []deals.Deal, best deals.Deal, lang i18n.Lang) ([]MarketListing, error) {
	candidates, saved := []deals.Deal{}, []deals.Deal{}
	for _, d := range list {
		p := d.Product
		if d.Facts.Comparison != best.Facts.Comparison || !d.Facts.Eligible || d.Facts.ProductMismatch || d.Stale ||
			p.Reserved || p.Promoted || d.Bid != nil || p.PriceCents == nil {
			continue
		}
		if d.SavedAtMS > 0 {
			saved = append(saved, d)
		} else {
			candidates = append(candidates, d)
		}
	}
	if err := s.WithChecks(ctx, saved, lang); err != nil {
		return nil, err
	}
	out := []MarketListing{}
	for _, d := range append(candidates, saved...) {
		if d.Scam.Level == "likely" {
			continue
		}
		p := d.Product
		listing := MarketListing{ID: p.ID, Title: p.Title, URL: p.URL, City: p.City, PriceCents: *p.PriceCents, FirstSeenMS: d.FirstSeenMS}
		if d.Scam.Level != "none" && d.Scam.Level != "" {
			check := d.Scam
			listing.Scam = &check
		}
		out = append(out, listing)
	}
	slices.SortStableFunc(out, func(a, b MarketListing) int {
		return cmp.Or(cmp.Compare(a.PriceCents, b.PriceCents), cmp.Compare(a.ID, b.ID))
	})
	return out[:min(len(out), marketLimit)], nil
}

// Deal is one listing of the watch, judged as Deals judges it and with its
// checks, whichever view it is in. found is false when the watch has no
// listing with that ID.
func (s *Store) Deal(ctx context.Context, cfg config.Config, now time.Time, listing string, lang i18n.Lang) (deals.Deal, bool, error) {
	list, _, _, err := s.AssessedDeals(ctx, cfg, now, lang)
	if err != nil {
		return deals.Deal{}, false, err
	}
	for _, d := range list {
		if d.Product.ID == listing {
			one := []deals.Deal{own(d)}
			if err = s.WithChecks(ctx, one, lang); err == nil {
				err = s.withBids(ctx, one, cfg, now)
			}
			return one[0], true, err
		}
	}
	return deals.Deal{}, false, nil
}

// discoveryRound is how long a price-first product takes to search each of
// its six windows once (DiscoverySearch): what it finds in that time was
// already on sale when it started.
const discoveryRound = 6 * config.CheckEverySeconds * time.Second

// newBidWindow is how long after it is first seen a bid listing counts as
// just put on.
const newBidWindow = 24 * time.Hour

// withBids fills in what the deals' BidInfo can't know from the listings
// alone: whether a bid listing was just put on, and its bids when a listing
// page read them in the last hours (the price checker, ListingBidsAge).
func (s *Store) withBids(ctx context.Context, list []deals.Deal, cfg config.Config, now time.Time) error {
	ids := []string{}
	for _, d := range list {
		if d.Bid != nil {
			ids = append(ids, d.Product.ID)
		}
	}
	if len(ids) == 0 || s.WatchID == "" {
		return nil
	}
	search, err := s.Queries.GetWatchSearch(ctx, db.GetWatchSearchParams{WatchID: s.WatchID, SearchKey: cfg.Search.Key()})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	// What the product's first round found was on sale before it started,
	// so only what came after can be new. A manual search has one window.
	// A round that ran late (no scraper free) can still call an old listing
	// new.
	newAfter := search.BaselineAt
	if cfg.Search.SmartDeals() {
		newAfter = newAfter.Add(discoveryRound)
	}
	read, err := s.RecentListingBids(ctx, ids, now.Add(-ListingBidsAge))
	if err != nil {
		return err
	}
	for i := range list {
		bid := list[i].Bid
		if bid == nil {
			continue
		}
		seen := time.UnixMilli(list[i].FirstSeenMS)
		bid.New = search.WatchID != "" && seen.After(newAfter) && now.Sub(seen) <= newBidWindow
		if bids, ok := read[list[i].Product.ID]; ok {
			bid.Bids = new(len(bids))
			for _, b := range bids {
				if bid.HighestCents == nil || b.Cents > *bid.HighestCents {
					bid.HighestCents = new(b.Cents)
				}
			}
		}
	}
	return nil
}

// dealLoadTimeout is how long loading and assessing a cached list may take.
const dealLoadTimeout = 30 * time.Second

// AssessedDeals returns the watch's deals of the last 7 days, assessed and
// sorted, with when they were assessed: from the DealCache when it holds
// them (#111). The list may be shared: change an item only after own.
func (s *Store) AssessedDeals(ctx context.Context, cfg config.Config, now time.Time, lang i18n.Lang) ([]deals.Deal, bool, time.Time, error) {
	load := func(ctx context.Context) ([]deals.Deal, bool, error) {
		list, truncated, err := s.LoadDeals(ctx, s.Queries, cfg, now)
		if err != nil {
			return nil, false, err
		}
		deals.AssessDeals(list, cfg, now, lang)
		deals.SortDeals(list)
		return list, truncated, nil
	}
	if s.DealCache == nil || s.WatchID == "" {
		if !gateAllows(ctx) {
			return nil, false, now, ErrTooManyReads
		}
		list, truncated, err := load(ctx)
		return list, truncated, now, err
	}
	checked, err := s.Queries.WatchLastSuccess(ctx, s.WatchID)
	if err != nil {
		return nil, false, now, err
	}
	hash, err := configHash(cfg)
	if err != nil {
		return nil, false, now, err
	}
	key := dealKey{watch: s.WatchID, config: hash, lang: lang}
	if checked != nil {
		key.checked = checked.UnixMilli()
	}
	// The load serves everyone waiting for it: one caller that goes away
	// doesn't fail the others.
	// Others may wait for this load: it doesn't end with the request that
	// started it, but it does end.
	return s.DealCache.get(ctx, key, now, func() ([]deals.Deal, bool, error) {
		detached, cancel := context.WithTimeout(context.WithoutCancel(ctx), dealLoadTimeout)
		defer cancel()
		return load(detached)
	})
}

// DealDetails adds to items, which the caller owns (own), the checks behind
// their scam scores and their bids, as Deals does for its page.
func (s *Store) DealDetails(ctx context.Context, items []deals.Deal, cfg config.Config, now time.Time, lang i18n.Lang) error {
	if err := s.WithChecks(ctx, items, lang); err != nil {
		return err
	}
	return s.withBids(ctx, items, cfg, now)
}

// Own returns a copy of d its caller may change (see AssessedDeals).
func Own(d deals.Deal) deals.Deal { return own(d) }

// Deals returns the deals of filter, with their texts in lang.
func (s *Store) Deals(ctx context.Context, cfg config.Config, now time.Time, filter string, offset, limit int, lang i18n.Lang) (DealsView, error) {
	out := DealsView{Items: []deals.Deal{}, Offset: offset, AssessedMS: now.UnixMilli(), Rules: viewRules(cfg.DealRules())}
	list, truncated, assessed, err := s.AssessedDeals(ctx, cfg, now, lang)
	if err != nil {
		return out, err
	}
	out.Truncated, out.AssessedMS = truncated, assessed.UnixMilli()
	selected := []deals.Deal{}
	for _, d := range list {
		active := !d.Stale
		hiddenByPreference := d.Product.Reserved && !cfg.Search.IncludeReserved
		saved := d.SavedAtMS > 0 && !d.Facts.ProductMismatch && active && !hiddenByPreference
		// Bid listings aren't saved (AssessDeals), but the ones in reach show
		// with the saved deals, after them and marked as bids (SortDeals).
		bidInReach := d.Bid != nil && d.Bid.InReach && !hiddenByPreference
		review := !d.Facts.Eligible || d.Stale
		if saved {
			out.Saved++
		}
		if review {
			out.Review++
		}
		if bidInReach && !saved {
			out.Bids++
		}
		// Dashboard picks are actionable saved observations. Keep reserved,
		// promoted and questionable records in the existing detailed views.
		if filter == "overview" && (!saved || !d.Facts.Eligible || d.Product.Reserved || d.Product.Promoted || d.Bid != nil || !deals.Priced(d.Product, cfg.DealRules())) {
			continue
		}
		if filter == "saved" && !saved && !bidInReach || filter == "review" && !review || filter == "all" && (!d.Facts.Eligible || !active) {
			continue
		}
		selected = append(selected, own(d))
		if d.AtTarget {
			out.AtTarget++
		}
	}
	out.Total = len(selected)
	if offset < out.Total {
		out.Items = selected[offset:min(offset+limit, out.Total)]
	}
	out.HasMore = offset+len(out.Items) < out.Total
	// Only the page shown needs the checks behind its scam scores.
	if err = s.WithChecks(ctx, out.Items, lang); err != nil {
		return out, err
	}
	if err = s.withBids(ctx, out.Items, cfg, now); err != nil {
		return out, err
	}
	if filter == "overview" && offset == 0 {
		// The first pick that isn't a likely scam, by its checks, is the
		// dashboard's best price (bestPick in Overview.tsx).
		for _, d := range out.Items {
			if d.Scam.Level != "likely" {
				out.Market, err = s.marketOf(ctx, list, d, lang)
				break
			}
		}
		// Without one, the dashboard still shows what is on sale: the market
		// of the biggest group of comparable listings.
		if out.Market == nil && err == nil {
			if ref, ok := marketReference(list); ok {
				out.Market, err = s.marketOf(ctx, list, ref, lang)
			}
		}
	}
	return out, err
}

// marketReference is a listing of the biggest group of comparable listings
// on sale now, as marketOf counts them, and the cheaper group on a tie; ok is
// false when nothing is on sale. Listings already known as likely scams don't
// count, as marketOf leaves them out.
func marketReference(list []deals.Deal) (deals.Deal, bool) {
	type group struct {
		ref      deals.Deal
		size     int
		cheapest int64
	}
	groups := map[string]*group{}
	var best *group
	for _, d := range list {
		p := d.Product
		if d.Facts.Comparison == "" || !d.Facts.Eligible || d.Facts.ProductMismatch || d.Stale ||
			p.Reserved || p.Promoted || d.Bid != nil || p.PriceCents == nil || d.Scam.Level == "likely" {
			continue
		}
		g := groups[d.Facts.Comparison]
		if g == nil {
			g = &group{ref: d, cheapest: *p.PriceCents}
			groups[d.Facts.Comparison] = g
		}
		g.size++
		g.cheapest = min(g.cheapest, *p.PriceCents)
		if best == nil || g.size > best.size || g.size == best.size && g.cheapest < best.cheapest {
			best = g
		}
	}
	if best == nil {
		return deals.Deal{}, false
	}
	return best.ref, true
}

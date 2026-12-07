package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/deals"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/scam"
)

func dealConfig() config.Config {
	c := config.DefaultConfig()
	c.Notifications.MaxPrice = ptr(marktplaats.Money(25000))
	return c
}
func dealProduct(id string, price int64) marktplaats.Product {
	p := sample(id, price)
	p.Title = "PS5 Slim Disc 1TB"
	return p
}
func mustDeals(t *testing.T, s *Store, cfg config.Config, now time.Time, filter string) DealsView {
	t.Helper()
	d, err := s.Deals(context.Background(), cfg, now, filter, 0, 100, i18n.EN)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestDealsSaveAboveTargetWithoutTelegramAndSurviveReopen(t *testing.T) {
	s := testStore(t)
	c, now := dealConfig(), time.Now()
	products := []marktplaats.Product{}
	for i, price := range []int64{32000, 39000, 40000, 40000, 41000, 42000} {
		products = append(products, dealProduct(fmt.Sprintf("m%d", i), price))
	}
	r := mustRecord(t, s, products, c, now)
	if r.Queued != 0 {
		t.Fatal("saved deals sent Telegram messages")
	}
	view := mustDeals(t, s, c, now, "saved")
	if view.Total != 1 || view.Items[0].AtTarget || !view.Items[0].GoodDeal {
		t.Fatalf("shortlist: %+v", view)
	}
	s = reopen(t, s)
	view = mustDeals(t, s, c, now.Add(3*24*time.Hour), "saved")
	if view.Total != 0 || view.Saved != 0 {
		t.Fatal("stale deal remained in active saved picks")
	}
	view = mustDeals(t, s, c, now.Add(3*24*time.Hour), "review")
	var savedHistory *deals.Deal
	for i := range view.Items {
		if view.Items[i].SavedAtMS > 0 {
			savedHistory = &view.Items[i]
			break
		}
	}
	if view.Total != len(products) || savedHistory == nil || !savedHistory.Stale || savedHistory.GoodDeal {
		t.Fatalf("saved history lost instead of moving to review: %+v", view)
	}
	products[0].PriceCents = ptr(int64(45000))
	products[0].Reserved = true
	c.Search.IncludeReserved = false
	mustRecord(t, s, products[:1], c, now.Add(3*24*time.Hour))
	view = mustDeals(t, s, c, now.Add(3*24*time.Hour), "review")
	var reserved *deals.Deal
	for i := range view.Items {
		if view.Items[i].Product.ID == products[0].ID {
			reserved = &view.Items[i]
			break
		}
	}
	if reserved == nil || reserved.Facts.Eligible || *reserved.BestPrice != 32000 {
		t.Fatal("saved record lost price history or reserved warning")
	}
}

func TestReservedDealToggleIsPerWatch(t *testing.T) {
	s, c, now := testStore(t), dealConfig(), time.Now()
	p := dealProduct("m930", 20000)
	p.Reserved = true
	c.Search.IncludeReserved = true
	mustRecord(t, s, []marktplaats.Product{p}, c, now)
	if view := mustDeals(t, s, c, now, "saved"); view.Total != 1 || !view.Items[0].Facts.Eligible || !view.Items[0].Product.Reserved {
		t.Fatalf("enabled reserved listing missing: %+v", view)
	}
	c.Search.IncludeReserved = false
	if view := mustDeals(t, s, c, now, "saved"); view.Total != 0 {
		t.Fatalf("disabled reserved listing remained: %+v", view)
	}
	if view := mustDeals(t, s, c, now, "review"); view.Total != 1 || view.Items[0].Facts.Eligible {
		t.Fatalf("disabled reserved listing not held for review: %+v", view)
	}
}

func TestOldObservationsLeaveActiveDealViewsAfterThirtyMinutes(t *testing.T) {
	s, c, now := testStore(t), dealConfig(), time.Now()
	mustRecord(t, s, []marktplaats.Product{dealProduct("m1", 20000)}, c, now)
	for _, filter := range []string{"saved", "all"} {
		if view := mustDeals(t, s, c, now.Add(deals.DealFreshness+time.Millisecond), filter); view.Total != 0 {
			t.Fatalf("%s retained unavailable candidate: %+v", filter, view)
		}
	}
	if view := mustDeals(t, s, c, now.Add(deals.DealFreshness+time.Millisecond), "review"); view.Total != 1 || !view.Items[0].Stale || view.Items[0].SavedAtMS == 0 {
		t.Fatalf("expired candidate history unavailable in review: %+v", view)
	}
}

func TestDealsAreScopedToWatchAndSearch(t *testing.T) {
	s, c, now := testStore(t), dealConfig(), time.Now()
	mustRecord(t, s, []marktplaats.Product{dealProduct("m1", 20000)}, c, now)
	if got := mustDeals(t, s, c, now, "saved"); got.Total != 1 {
		t.Fatal(got)
	}
	other := newWatch(t, s, c)
	if got := mustDeals(t, other, c, now, "saved"); got.Total != 0 {
		t.Fatal("watch leaked deals")
	}
	c.Search.Query = "ps5 pro"
	if got := mustDeals(t, s, c, now, "saved"); got.Total != 0 {
		t.Fatal("search leaked deals")
	}
	c.Search.Query = "ps5"
	if got := mustDeals(t, s, c, now, "saved"); got.Total != 1 {
		t.Fatal("old search history removed")
	}
}

func TestTargetCrossingAlertsOnceEvenForOneCent(t *testing.T) {
	s, c, now := testStore(t), dealConfig(), time.Now()
	c.Notifications.Enabled = true
	p := dealProduct("m1", 25001)
	mustRecord(t, s, []marktplaats.Product{p}, c, now)
	p.PriceCents = ptr(int64(25000))
	if got := mustRecord(t, s, []marktplaats.Product{p}, c, now.Add(time.Minute)); got.Queued != 1 {
		t.Fatal(got)
	}
	alerts, _ := s.Pending()
	if len(alerts) != 1 || !strings.HasPrefix(alerts[0].EventID, "target:") {
		t.Fatal(alerts)
	}
	if got := mustRecord(t, s, []marktplaats.Product{p}, c, now.Add(2*time.Minute)); got.Queued != 0 {
		t.Fatal("repeat alert")
	}
	p.PriceCents = ptr(int64(26000))
	mustRecord(t, s, []marktplaats.Product{p}, c, now.Add(3*time.Minute))
	p.PriceCents = ptr(int64(25000))
	if got := mustRecord(t, s, []marktplaats.Product{p}, c, now.Add(4*time.Minute)); got.Queued != 0 {
		t.Fatal("price oscillation duplicated alert")
	}
}

func TestSavingTargetReassessesWithoutAlertsOrCursorAdvance(t *testing.T) {
	s, c, now := testStore(t), dealConfig(), time.Now()
	ensureWatch(t, s, c)
	rev := int64(1)
	mustRecord(t, s, []marktplaats.Product{dealProduct("m1", 26000)}, c, now)
	before, err := s.DiscoverySearch(c)
	if err != nil {
		t.Fatal(err)
	}
	c.Notifications.MaxPrice = ptr(marktplaats.Money(27000))
	if _, err = s.SaveSettings(c, rev); err != nil {
		t.Fatal(err)
	}
	if got := mustDeals(t, s, c, now, "saved"); got.Total != 1 {
		t.Fatal("target change did not update shortlist")
	}
	after, _ := s.DiscoverySearch(c)
	if before.Values().Encode() != after.Values().Encode() {
		t.Fatal("settings save advanced discovery")
	}
	if alerts, _ := s.Pending(); len(alerts) != 0 {
		t.Fatal("target change replayed old alerts")
	}
}

func TestDiscoveryPreservesExplicitCategoriesAndAccessorySearches(t *testing.T) {
	s, c, now := testStore(t), dealConfig(), time.Now()
	c.Search.Query = "PS5 controller"
	mustRecord(t, s, nil, c, now)
	search, err := s.DiscoverySearch(c)
	if err != nil || search.CategoryID != nil {
		t.Fatal("accessory search became console search", err)
	}
	c.Search.Query = "ps5"
	c.Search.ParentCategoryID, c.Search.CategoryID = ptr(356), ptr(2952)
	mustRecord(t, s, nil, c, now)
	search, err = s.DiscoverySearch(c)
	if err != nil || search.CategoryID == nil || *search.CategoryID != 2952 {
		t.Fatal("explicit category overridden", err)
	}
}

func TestOverviewRanksFreshActionablePicksAndCountsBeforePagination(t *testing.T) {
	s := testStore(t)
	c, now := dealConfig(), time.Now()
	c.Search.IncludeReserved = true
	mustRecord(t, s, []marktplaats.Product{dealProduct("m900", 17000)}, c, now.Add(-time.Hour))
	products := []marktplaats.Product{}
	for i, price := range []int64{23000, 20000, 22000, 21000} {
		products = append(products, dealProduct(fmt.Sprintf("m91%d", i), price))
	}
	reserved, promoted, accessory := dealProduct("m920", 19000), dealProduct("m921", 18000), dealProduct("m922", 5000)
	reserved.Reserved, promoted.Promoted = true, true
	accessory.Title = "PS5 controller"
	products = append(products, reserved, promoted, accessory)
	mustRecord(t, s, products, c, now)
	view, err := s.Deals(context.Background(), c, now, "overview", 0, 3, i18n.EN)
	if err != nil {
		t.Fatal(err)
	}
	if view.Total != 4 || view.AtTarget != 4 || len(view.Items) != 3 || !view.HasMore {
		t.Fatalf("incorrect overview totals: %+v", view)
	}
	for i, d := range view.Items {
		if *d.Product.PriceCents != int64(20000+i*1000) || d.Product.Reserved || d.Product.Promoted || d.Stale || !d.Facts.Eligible {
			t.Fatalf("incorrect pick: %+v", d)
		}
	}
	// The ruler: the market around the best pick, cheapest first, without the
	// stale, reserved, promoted and mismatched listings.
	market := []int64{}
	for _, l := range view.Market {
		market = append(market, l.PriceCents)
		if l.URL == "" || l.Title == "" || l.FirstSeenMS != now.UnixMilli() {
			t.Fatalf("market listing %+v", l)
		}
	}
	if !slices.Equal(market, []int64{20000, 21000, 22000, 23000}) {
		t.Fatalf("market %v, want the four current listings", market)
	}
	// A check that makes the cheapest pick a likely scam takes it off the
	// ruler as well as out of the best price.
	ai := scam.AICheck{Percent: 80, Verdict: "likely_scam", Summary: "Odd", Reasons: []string{}, OddDetails: []string{}, Complete: true, Model: "test", CheckedMS: now.UnixMilli()}
	if err := s.SaveAICheck(context.Background(), products[1], ai); err != nil {
		t.Fatal(err)
	}
	checked := mustDeals(t, s, c, now, "overview")
	market = market[:0]
	for _, l := range checked.Market {
		market = append(market, l.PriceCents)
	}
	if !slices.Equal(market, []int64{21000, 22000, 23000}) || checked.Items[0].Scam.Level != "likely" {
		t.Fatalf("market %v with the likely scam at 20000 (%s)", market, checked.Items[0].Scam.Level)
	}
	if other := mustDeals(t, s, c, now, "saved"); other.Market != nil {
		t.Fatalf("only the overview has a market: %+v", other.Market)
	}
	if expired := mustDeals(t, s, c, now.Add(deals.DealFreshness+time.Second), "overview"); expired.Total != 0 || expired.AtTarget != 0 || expired.Market != nil {
		t.Fatalf("expired picks remained: %+v", expired)
	}
}

// Without a saved pick the overview still has the market: the biggest group
// of comparable listings on sale, cheapest first.
func TestOverviewMarketWithoutAPick(t *testing.T) {
	s := testStore(t)
	c, now := dealConfig(), time.Now()
	products := []marktplaats.Product{}
	for i, price := range []int64{32000, 30000, 31000} {
		products = append(products, dealProduct(fmt.Sprintf("m93%d", i), price))
	}
	digital := dealProduct("m940", 28000)
	digital.Title = "PS5 Slim Digital"
	products = append(products, digital)
	mustRecord(t, s, products, c, now)
	view := mustDeals(t, s, c, now, "overview")
	if view.Total != 0 {
		t.Fatalf("over the max and not cheap, nothing is a pick: %+v", view.Items)
	}
	market := []int64{}
	for _, l := range view.Market {
		market = append(market, l.PriceCents)
	}
	if !slices.Equal(market, []int64{30000, 31000, 32000}) {
		t.Fatalf("market %v, want the three Disc listings", market)
	}
	if empty := mustDeals(t, s, c, now.Add(deals.DealFreshness+time.Second), "overview"); empty.Market != nil {
		t.Fatalf("nothing on sale, still a market: %+v", empty.Market)
	}
}

func TestDealConfigurationAndRollback(t *testing.T) {
	c := config.DefaultConfig()
	c.Notifications.Enabled = true
	if c.Validate() == nil {
		t.Fatal("enabled price-first alerts without a ceiling")
	}
	c.Search.Discovery = "manual"
	if err := c.Validate(); err != nil {
		t.Fatal("manual compatibility lost", err)
	}
	c.Search.Discovery = "unknown"
	if c.Validate() == nil {
		t.Fatal("invalid discovery accepted")
	}
	s := testStore(t)
	c = dealConfig()
	ensureWatch(t, s, c)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Record(ctx, []marktplaats.Product{dealProduct("m1", 20000)}, c, time.Now()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if got := mustDeals(t, s, c, time.Now(), "saved"); got.Total != 0 {
		t.Fatal("cancelled transaction left deals")
	}
}

func TestPreviouslySavedWrongProductsMoveToReviewWithoutDataLoss(t *testing.T) {
	for _, query := range []string{"ps5", "iphone 15"} {
		t.Run(query, func(t *testing.T) {
			s, c, now := testStore(t), dealConfig(), time.Now()
			c.Search.Query = query
			good := dealProduct("m1", 20000)
			good.Title, good.Description = query, ""
			bad := good
			bad.ID, bad.Title = "m2", query+" hoesje"
			mustRecord(t, s, []marktplaats.Product{good, bad}, c, now)
			// Simulate a row shortlisted by the older keyword-only classifier.
			execSQL(t, s, `UPDATE watch_deals SET saved_at = $1, saved_reason = 'Legacy saved deal' WHERE item_id = $2`, now, bad.ID)
			for _, filter := range []string{"saved", "all"} {
				view := mustDeals(t, s, c, now, filter)
				if view.Total != 1 || view.Saved != 1 || view.Review != 1 || view.Items[0].Product.ID != good.ID {
					t.Fatalf("%s still includes unrelated product: %+v", filter, view)
				}
			}
			review := mustDeals(t, s, c, now, "review")
			if review.Total != 1 || review.Items[0].Product.ID != bad.ID || review.Items[0].SavedAtMS != now.UnixMilli() || review.Items[0].SavedReason != "Legacy saved deal" {
				t.Fatalf("review lost saved history: %+v", review)
			}
		})
	}
}

// A product's saved deals show the bid listings in reach after the buy-now
// ones, never saved, and say which were just listed and what bids are known.
func TestBidListingsInReachShowWithSavedDeals(t *testing.T) {
	s, c, now := testStore(t), dealConfig(), time.Now()
	bid := func(id, kind string, price int64) marktplaats.Product {
		p := dealProduct(id, price)
		p.PriceType = kind
		return p
	}
	mustRecord(t, s, []marktplaats.Product{dealProduct("m9100", 20000), bid("m9101", "MIN_BID", 0), bid("m9102", "MIN_BID", 30000)}, c, now)
	later := now.Add(discoveryRound + time.Minute)
	mustRecord(t, s, []marktplaats.Product{dealProduct("m9100", 20000), bid("m9101", "MIN_BID", 0), bid("m9102", "MIN_BID", 30000), bid("m9103", "FAST_BID", 0)}, c, later)
	if err := s.SaveListingBids(context.Background(), "m9103", nil, later); err != nil {
		t.Fatal(err)
	}
	view := mustDeals(t, s, c, later, "saved")
	ids := []string{}
	for _, d := range view.Items {
		ids = append(ids, d.Product.ID)
	}
	if !slices.Equal(ids, []string{"m9100", "m9101", "m9103"}) || view.Saved != 1 || view.Bids != 2 {
		t.Fatalf("saved view %v (saved %d), want f1 then the bid listings in reach", ids, view.Saved)
	}
	old, fresh := view.Items[1].Bid, view.Items[2].Bid
	if old == nil || !old.LowStart || old.New || old.Bids != nil || view.Items[1].SavedAtMS != 0 {
		t.Fatalf("m9101: %+v saved %d", old, view.Items[1].SavedAtMS)
	}
	if fresh == nil || !fresh.New || fresh.Bids == nil || *fresh.Bids != 0 || fresh.HighestCents != nil {
		t.Fatalf("m9103: %+v", fresh)
	}
	if view := mustDeals(t, s, c, later, "all"); view.Total != 4 {
		t.Fatalf("all view has %d listings, want 4", view.Total)
	}
	if view := mustDeals(t, s, c, later, "overview"); len(view.Items) != 1 || view.Items[0].Product.ID != "m9100" {
		t.Fatalf("dashboard picks: %+v", view.Items)
	}
}

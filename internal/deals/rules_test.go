package deals

import (
	"fmt"
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
)

// The deal rules an admin sets (config.DealRules) change what AssessDeals and
// AlertMatches make of the same listings.

func withRules(c config.Config, change func(*config.DealRules)) config.Config {
	r := config.DefaultDealRules()
	change(&r)
	c.Rules = r
	return c
}

func TestDefaultRulesAreTheBuiltInOnes(t *testing.T) {
	c, now := dealConfig(), time.Now()
	rows := []Deal{}
	for i, price := range []int64{32000, 39000, 40000, 40000, 41000, 42000} {
		rows = append(rows, Deal{Product: dealProduct(fmt.Sprintf("m%d", i), price), LastSeenMS: now.UnixMilli()})
	}
	plain := append([]Deal(nil), rows...)
	AssessDeals(plain, c, now, i18n.EN)
	explicit := append([]Deal(nil), rows...)
	AssessDeals(explicit, withRules(c, func(*config.DealRules) {}), now, i18n.EN)
	for i := range plain {
		if plain[i].GoodDeal != explicit[i].GoodDeal || plain[i].ComparableN != explicit[i].ComparableN {
			t.Fatalf("default rules differ from no rules at %d", i)
		}
	}
}

func TestBidFromCountsAsAPrice(t *testing.T) {
	now := time.Now()
	bid := func(id string, cents int64) marktplaats.Product {
		p := dealProduct(id, cents)
		p.PriceType = "MIN_BID"
		return p
	}
	rows := []Deal{}
	for i, price := range []int64{40000, 40000, 41000, 42000, 43000} {
		rows = append(rows, Deal{Product: bid(fmt.Sprintf("b%d", i), price), LastSeenMS: now.UnixMilli()})
	}
	rows = append(rows, Deal{Product: bid("cheap", 24000), LastSeenMS: now.UnixMilli()}, Deal{Product: bid("low", 100), LastSeenMS: now.UnixMilli()})
	off := append([]Deal(nil), rows...)
	AssessDeals(off, dealConfig(), now, i18n.EN)
	if off[5].Bid == nil || off[5].AtTarget || off[5].GoodDeal {
		t.Fatalf("a bid listing counted without the rule: %+v", off[5])
	}
	c := withRules(dealConfig(), func(r *config.DealRules) { r.BidFrom = true })
	on := append([]Deal(nil), rows...)
	AssessDeals(on, c, now, i18n.EN)
	if on[5].Bid != nil || !on[5].AtTarget || !on[5].GoodDeal || on[5].MedianCents == nil || *on[5].MedianCents != 41000 {
		t.Fatalf("a bid from €240 should be a deal under the rule: %+v", on[5])
	}
	if on[6].Bid == nil || !on[6].Bid.LowStart {
		t.Fatalf("a bid from €1 is no price: %+v", on[6])
	}
	if !AlertMatches(c, on[5].Product) || AlertMatches(dealConfig(), on[5].Product) || AlertMatches(c, on[6].Product) {
		t.Fatal("alerts don't follow the rule")
	}
	// A manual product keeps its own price types: bids only stays bids only.
	manual := withRules(dealConfig(), func(r *config.DealRules) { r.BidFrom = true })
	manual.Search.Discovery, manual.Notifications.AllowedPriceTypes = "manual", []string{"MIN_BID"}
	if !AlertMatches(manual, on[5].Product) {
		t.Fatal("a manual bids-only product lost its bid alerts")
	}
}

func TestModelComparisonGroupsWhatExactKeepsApart(t *testing.T) {
	now := time.Now()
	titles := []string{"PS5 Slim Disc 1TB", "PlayStation 5 Disc Edition met controller", "PS5 disc + 2 controllers", "PlayStation 5 Slim Disc", "PS5 Disc", "Sony PlayStation 5 disc"}
	rows := []Deal{}
	for i, title := range titles {
		p := dealProduct(fmt.Sprintf("m%d", i), int64(40000+i*1000))
		p.Title = title
		p.Attributes = []marktplaats.Attribute{{Key: "condition", Value: "Gebruikt"}}
		rows = append(rows, Deal{Product: p, LastSeenMS: now.UnixMilli()})
	}
	exact := append([]Deal(nil), rows...)
	AssessDeals(exact, dealConfig(), now, i18n.EN)
	if exact[0].MedianCents != nil {
		t.Fatal("exact comparison pooled different titles")
	}
	model := append([]Deal(nil), rows...)
	AssessDeals(model, withRules(dealConfig(), func(r *config.DealRules) { r.Compare = "model" }), now, i18n.EN)
	if model[0].MedianCents == nil || model[0].ComparableN != 5 {
		t.Fatalf("model comparison: %+v", model[0])
	}
	pro := dealProduct("pro", 40000)
	pro.Title = "PS5 Pro"
	digital := dealProduct("dig", 40000)
	digital.Title = "PS5 Digital"
	broken := dealProduct("nw", 40000)
	broken.Attributes = []marktplaats.Attribute{{Key: "condition", Value: "Niet werkend"}}
	r := config.DefaultDealRules()
	r.Compare = "model"
	opts := classifyOptions{rules: r}
	group := classify(rows[0].Product, dealConfig().Search, opts).Comparison
	if classify(pro, dealConfig().Search, opts).Comparison == group || classify(digital, dealConfig().Search, opts).Comparison == group || classify(broken, dealConfig().Search, opts).Comparison != "" {
		t.Fatal("model comparison mixes Pro, digital or not working")
	}
}

func TestWordListsAndAccessoriesFollowTheRules(t *testing.T) {
	search := config.DefaultConfig().Search
	p := dealProduct("m1", 40000)
	p.Description = "Werkt prima, hoesje kapot"
	if classify(p, search, classifyOptions{rules: config.DefaultDealRules()}).Eligible {
		t.Fatal("kapot should leave it out by default")
	}
	r := config.DefaultDealRules()
	r.Damage = []string{"defect"}
	if !classify(p, search, classifyOptions{rules: r}).Eligible {
		t.Fatal("kapot taken off the list still leaves it out")
	}
	r.Rental = append(r.Rental, "lease")
	p.Description = "Ook als lease mogelijk"
	if classify(p, search, classifyOptions{rules: r}).Eligible {
		t.Fatal("an added rental word doesn't leave it out")
	}
	wanted := dealProduct("m2", 40000)
	wanted.Title = "PS5 gezocht"
	described := dealProduct("m3", 40000)
	described.Description = "Niet gezocht, gewoon te koop"
	if classify(wanted, search, classifyOptions{rules: r}).Eligible || !classify(described, search, classifyOptions{rules: r}).Eligible {
		t.Fatal("a single wanted word counts in the title only")
	}
	shop := dealProduct("m5", 40000)
	shop.Description = "We buy and sell consoles, zie mijn andere advertenties"
	searching := dealProduct("m6", 40000)
	searching.Description = "Ik zoek een ruil"
	if !classify(shop, search, classifyOptions{rules: r}).Eligible || classify(searching, search, classifyOptions{rules: r}).Eligible {
		t.Fatal("wanted words count in the title, wanted phrases anywhere")
	}

	phone := search
	phone.Query = "iphone 12"
	sleeve := marktplaats.Product{ID: "m4", Title: "iPhone 12 hoesje", PriceCents: ptr(int64(1500)), PriceType: "FIXED"}
	if classify(sleeve, phone, classifyOptions{rules: config.DefaultDealRules()}).Eligible {
		t.Fatal("a case is an accessory by default")
	}
	r = config.DefaultDealRules()
	r.AccessoriesOff = []string{"cases"}
	if !classify(sleeve, phone, classifyOptions{rules: r}).Eligible {
		t.Fatal("cases switched off still leave it out")
	}
	r.AccessoryWords = []string{"hoesje"}
	if classify(sleeve, phone, classifyOptions{rules: r}).Eligible {
		t.Fatal("an added accessory word doesn't leave it out")
	}
	etui := marktplaats.Product{ID: "m7", Title: "iPhone 12 étui", PriceCents: ptr(int64(1500)), PriceType: "FIXED"}
	r.AccessoryWords = []string{"étui"}
	if classify(etui, phone, classifyOptions{rules: r}).Eligible {
		t.Fatal("an own word with an accent doesn't match")
	}
}

func TestPercentsAndPromotedFollowTheRules(t *testing.T) {
	now := time.Now()
	rows := []Deal{}
	for i, price := range []int64{34000, 40000, 40000, 40000, 41000, 42000} {
		rows = append(rows, Deal{Product: dealProduct(fmt.Sprintf("m%d", i), price), LastSeenMS: now.UnixMilli()})
	}
	strict := append([]Deal(nil), rows...)
	AssessDeals(strict, withRules(dealConfig(), func(r *config.DealRules) { r.GoodDealPercent = 20 }), now, i18n.EN)
	loose := append([]Deal(nil), rows...)
	AssessDeals(loose, dealConfig(), now, i18n.EN)
	if strict[0].GoodDeal || !loose[0].GoodDeal {
		t.Fatalf("15%% under is good at 15, not at 20: %v %v", loose[0].GoodDeal, strict[0].GoodDeal)
	}
	review := append([]Deal(nil), rows...)
	AssessDeals(review, withRules(dealConfig(), func(r *config.DealRules) { r.GoodDealPercent, r.TooGoodPercent = 10, 88 }), now, i18n.EN)
	if review[0].Facts.Eligible {
		t.Fatal("under 88% of the market should be held for review")
	}
	rows = rows[:5]
	promoted := dealProduct("ad", 40000)
	promoted.Promoted = true
	rows = append(rows, Deal{Product: promoted, LastSeenMS: now.UnixMilli()})
	counted := append([]Deal(nil), rows...)
	AssessDeals(counted, withRules(dealConfig(), func(r *config.DealRules) { r.CountPromoted = true }), now, i18n.EN)
	if counted[0].MedianCents == nil || counted[5].GoodDeal {
		t.Fatalf("a promoted listing counts in the market but is no deal: %+v", counted[0])
	}
	stale := []Deal{{Product: dealProduct("old", 40000), LastSeenMS: now.Add(-40 * time.Minute).UnixMilli()}}
	AssessDeals(stale, withRules(dealConfig(), func(r *config.DealRules) { r.FreshMinutes = 60 }), now, i18n.EN)
	if stale[0].Stale {
		t.Fatal("seen 40 minutes ago is fresh under a 60-minute rule")
	}
}

func TestTryRulesCountsWhatEachRuleDoes(t *testing.T) {
	now := time.Now()
	c := dealConfig()
	c.Notifications.MaxPrice = ptr(marktplaats.Money(30000))
	rows := []Deal{}
	for i, price := range []int64{32000, 40000, 40000, 41000, 42000, 43000} {
		rows = append(rows, Deal{Product: dealProduct(fmt.Sprintf("m%d", i), price), FirstSeenMS: now.Add(-48 * time.Hour).UnixMilli(), LastSeenMS: now.Add(-3 * time.Hour).UnixMilli()})
	}
	broken := dealProduct("kapot", 20000)
	broken.Description = "Scherm kapot"
	bid := dealProduct("bid", 30000)
	bid.PriceType = "MIN_BID"
	rows = append(rows, Deal{Product: broken, FirstSeenMS: now.UnixMilli(), LastSeenMS: now.UnixMilli()}, Deal{Product: bid, FirstSeenMS: now.UnixMilli(), LastSeenMS: now.UnixMilli()})
	before := TryRules(rows, c, config.DefaultDealRules(), now)
	if before.Seen != 8 || before.Deals != 1 || before.Effects["damage"] != 1 || before.Words["damage"]["kapot"] != 1 || len(before.Examples["damage:kapot"]) != 1 {
		t.Fatalf("trial: %+v", before)
	}
	if before.Effects["fresh"] != 2 || before.Days != 2 || before.PerDay != .5 || before.Market == nil || before.Market.MedianCents != 40500 {
		t.Fatalf("trial counts: %+v %+v", before.Effects, before.Market)
	}
	if rows[0].Stale || rows[0].GoodDeal {
		t.Fatal("a trial changed the listings it was given")
	}
	r := config.DefaultDealRules()
	r.BidFrom = true
	after := TryRules(rows, c, r, now)
	changes := Changes(before, after)
	if after.Deals != 2 || len(changes.New) != 1 || changes.New[0].ID != "bid" || len(changes.Gone) != 0 || after.Effects["bid_from"] != 1 {
		t.Fatalf("changes: %+v %+v", after, changes)
	}
}

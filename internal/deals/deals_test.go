package deals

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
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

func TestDealClassifierRejectsMisleadingCheapResults(t *testing.T) {
	for _, tc := range []struct {
		title, description string
		price              int64
		kind               string
		eligible           bool
	}{
		{"PS5 Slim Disc 1TB", "Werkend, geen defecten", 23000, "FIXED", true},
		{"PS5 Slim met 2 controllers", "Werkend", 23000, "FIXED", true},
		{"PS5 Slim Disc", "", 2500, "FIXED", false},
		{"PS5 Slim Disc", "", 23000, "MIN_BID", false},
		{"PS5 Slim Disc", "Vanaf 230 euro", 23000, "FIXED", false},
		{"PS5 Slim Disc", "Prijs per maand", 23000, "FIXED", false},
		{"PS5 Slim Disc defect", "", 23000, "FIXED", false},
		{"PS5 Slim Disc", "Werkt niet", 23000, "FIXED", false},
		{"PS5 Slim Disc", "Ongetest", 23000, "FIXED", false},
		{"Gezocht PS5 Slim", "", 23000, "FIXED", false},
		{"PS5 controller", "Working controller", 5000, "FIXED", false},
		{"PS5 controller met kabel", "", 5000, "FIXED", false},
		{"Controller voor PS5 met kabel", "", 5000, "FIXED", false},
		{"PS5 Slim doos", "", 5000, "FIXED", false},
		{"PS5 Slim disc drive", "", 9000, "FIXED", false},
		{"PS5 games", "", 5000, "FIXED", false},
		{"PS5 Slim Disc", "Console niet inbegrepen", 5000, "FIXED", false},
		{"PS5 Slim Disc", "Inclusief account met games", 23000, "FIXED", false},
		{"PS4 Pro", "Works", 23000, "FIXED", false},
		{"PS5 Slim Disc", "", 0, "FIXED", false},
	} {
		t.Run(tc.title+tc.description+tc.kind+fmt.Sprint(tc.price), func(t *testing.T) {
			p := dealProduct("m1", tc.price)
			p.Title, p.Description, p.PriceType = tc.title, tc.description, tc.kind
			f := classifyDeal(p, dealConfig().Search)
			if f.Eligible != tc.eligible {
				t.Fatalf("eligible=%v, warnings=%v", f.Eligible, f.Warnings)
			}
		})
	}
}

// Warnings and extras are written in the reader's language; the comparison
// group is the same in both.
func TestDealTextsInBothLanguages(t *testing.T) {
	p := dealProduct("m1", 23000)
	p.Title, p.Description, p.Promoted = "PS5 met 2 controllers en 3 games", "zonder controller", true
	c := dealConfig()
	c.Search.Query = "ps5 slim"
	texts := map[i18n.Lang]DealFacts{}
	for _, lang := range []i18n.Lang{i18n.NL, i18n.EN} {
		rows := []Deal{{Product: p, LastSeenMS: time.Now().UnixMilli()}}
		AssessDeals(rows, c, time.Now(), lang)
		texts[lang] = rows[0].Facts
	}
	nl, en := texts[i18n.NL], texts[i18n.EN]
	if nl.Eligible || en.Eligible || nl.Comparison != en.Comparison || len(nl.Warnings) != len(en.Warnings) {
		t.Fatalf("languages differ:\n%+v\n%+v", nl, en)
	}
	wantNL := []string{"Gevraagde versie (slim) staat niet in de titel", "Versie niet genoemd; check bij de verkoper", "Disc of digital niet genoemd", "Geen controller erbij; reken de kosten mee", "Gepromote advertentie; telt niet mee in prijsvergelijkingen"}
	wantEN := []string{"Requested slim version is not confirmed in the title", "Version not stated; verify with the seller", "Disc/digital edition not stated", "No controller included; allow for its cost", "Promoted listing; excluded from price comparisons"}
	if strings.Join(nl.Warnings, "|") != strings.Join(wantNL, "|") || strings.Join(en.Warnings, "|") != strings.Join(wantEN, "|") {
		t.Fatalf("warnings:\n%q\n%q", nl.Warnings, en.Warnings)
	}
	if strings.Join(nl.Extras, "|") != "2 controllers|3 games|geen controller" || strings.Join(en.Extras, "|") != "2 controllers mentioned|3 games mentioned|No controller included" {
		t.Fatalf("extras:\n%q\n%q", nl.Extras, en.Extras)
	}
}

func TestDealFactsAndVersionRequirements(t *testing.T) {
	p := dealProduct("m1", 25000)
	p.Title = "PlayStation 5 Slim Disc 1 TB + 2 controllers + 3 games"
	f := classifyDeal(p, dealConfig().Search)
	if !f.Eligible || f.Model != "PS5 Slim" || f.Edition != "Disc" || f.Storage != "1 TB" || len(f.Extras) != 2 || f.ExtraCount != 5 {
		t.Fatalf("facts: %+v", f)
	}
	p.Title = "PS5 Disc met pro controller"
	f = classifyDeal(p, dealConfig().Search)
	if strings.Contains(f.Model, "Pro") || f.Comparison != "" {
		t.Fatalf("accessory upgraded console model: %+v", f)
	}
	p.Title = "PS5 Slim Digital"
	p.Description = "Compatible with PS5 Pro. Inclusief 2 controllers en 3 spellen."
	f = classifyDeal(p, dealConfig().Search)
	if f.Model != "PS5 Slim" || f.Edition != "Digital" || len(f.Extras) != 2 {
		t.Fatalf("description facts: %+v", f)
	}
	c := dealConfig()
	c.Search.Query = "ps5 pro"
	if classifyDeal(p, c.Search).Eligible {
		t.Fatal("slim accepted for a pro watch")
	}
	p.Title = "PS5 Pro Digital"
	if !classifyDeal(p, c.Search).Eligible {
		t.Fatal("explicit pro rejected")
	}
	p.Title = "Nintendo Switch OLED met 2 games"
	c.Search.Query = "nintendo switch"
	if got := classifyDeal(p, c.Search); !got.Eligible || got.Model != "Nintendo Switch OLED" {
		t.Fatal(got)
	}
	c.Search.Query = "switch 2"
	if classifyDeal(p, c.Search).Eligible {
		t.Fatal("OLED accepted as Switch 2")
	}
	p.Title = "Xbox Series S 512GB"
	c.Search.Query = "Xbox Series X"
	if classifyDeal(p, c.Search).Eligible {
		t.Fatal("Series S accepted as X")
	}
}

func TestDealComparisonsAreLeaveOneOutAndLikeForLike(t *testing.T) {
	c, now := dealConfig(), time.Now()
	rows := []Deal{}
	for i, price := range []int64{32000, 39000, 40000, 40000, 41000, 42000} {
		rows = append(rows, Deal{Product: dealProduct(fmt.Sprintf("m%d", i), price), LastSeenMS: now.UnixMilli()})
	}
	wrongVersion := dealProduct("m10", 100000)
	wrongVersion.Title = "PS5 Pro Disc 1TB"
	promoted := dealProduct("m11", 100000)
	promoted.Promoted = true
	old := Deal{Product: dealProduct("m12", 100000), LastSeenMS: now.Add(-8 * 24 * time.Hour).UnixMilli()}
	rows = append(rows, Deal{Product: wrongVersion, LastSeenMS: now.UnixMilli()}, Deal{Product: promoted, LastSeenMS: now.UnixMilli()}, old)
	AssessDeals(rows, c, now, i18n.EN)
	d := rows[0]
	if d.ComparableN != 5 || d.MedianCents == nil || *d.MedianCents != 40000 || !d.GoodDeal || d.AtTarget || d.BelowMedianPC != 20 {
		t.Fatalf("comparison: %+v", d)
	}
	if rows[6].GoodDeal || rows[7].MedianCents != nil || !rows[8].Stale {
		t.Fatal("incomparable, promoted or stale listing marked good")
	}
	rows = rows[:5]
	AssessDeals(rows, c, now, i18n.EN)
	// Reassessment must not retain a median when the comparison pool shrinks.
	if rows[0].ComparableN != 4 || rows[0].GoodDeal || rows[0].MedianCents != nil {
		t.Fatal("small sample called a bargain")
	}
}

func TestDealOutliersAndPriceFirstOrder(t *testing.T) {
	c, now := dealConfig(), time.Now()
	rows := []Deal{}
	for i, price := range []int64{10000, 20000, 20100, 50000, 50000, 50000, 50000, 50000} {
		p := dealProduct(fmt.Sprintf("m%d", i), price)
		if i == 2 {
			p.Title += " + 4 controllers + 8 games"
		}
		rows = append(rows, Deal{Product: p, LastSeenMS: now.UnixMilli()})
	}
	AssessDeals(rows, c, now, i18n.EN)
	if rows[0].Facts.Eligible || rows[0].GoodDeal || rows[0].AtTarget {
		t.Fatal("extreme outlier treated as a deal")
	}
	SortDeals(rows)
	if rows[0].Product.ID != "m1" || rows[1].Product.ID != "m2" {
		t.Fatal("extras overrode the cheaper asking price")
	}
}

func TestDealsDoNotMixNewAndUsedOrDifferentBundles(t *testing.T) {
	c, now := dealConfig(), time.Now()
	rows := []Deal{{Product: dealProduct("m1", 20000), LastSeenMS: now.UnixMilli()}}
	for i := 0; i < 6; i++ {
		p := dealProduct(fmt.Sprintf("m%d", i+2), 50000)
		if i < 3 {
			p.Description = "Nieuw in doos, ongeopend"
		} else {
			p.Title += " + 2 controllers"
		}
		rows = append(rows, Deal{Product: p, LastSeenMS: now.UnixMilli()})
	}
	AssessDeals(rows, c, now, i18n.EN)
	if rows[0].ComparableN != 0 || rows[0].MedianCents != nil || rows[0].GoodDeal {
		t.Fatal("different condition/bundle inflated value")
	}
	if rows[1].Facts.Condition != "New / sealed (seller claim)" {
		t.Fatal(rows[1].Facts)
	}
}

func TestDigitalConsoleWithExplicitAddedDrive(t *testing.T) {
	c := dealConfig()
	p := dealProduct("m1", 25000)
	p.Title = "PS5 Slim Digital + disc drive"
	if f := classifyDeal(p, c.Search); !f.Eligible || f.Edition != "Disc" {
		t.Fatal(f)
	}
	p.Title = "PS5 Slim zonder disc drive"
	if f := classifyDeal(p, c.Search); !f.Eligible || f.Edition != "Digital" {
		t.Fatal(f)
	}
}

// Bid listings show in a product's deals, apart from the buy-now ones: never
// at the max, a good deal or compared, and the alerts keep to fixed prices.
func TestBidListingsAreDealsApartFromBuyNow(t *testing.T) {
	c, now := dealConfig(), time.Now()
	rows := []Deal{}
	for i, price := range []int64{40000, 40000, 41000, 42000, 43000, 44000} {
		rows = append(rows, Deal{Product: dealProduct(fmt.Sprintf("m%d", i), price), LastSeenMS: now.UnixMilli()})
	}
	bid := func(id, kind string, price int64) Deal {
		p := dealProduct(id, price)
		p.PriceType = kind
		return Deal{Product: p, LastSeenMS: now.UnixMilli()}
	}
	rows = append(rows,
		bid("b-start", "MIN_BID", 23000), // a real start under the max
		bid("b-high", "MIN_BID", 30000),  // a real start over the max
		bid("b-zero", "MIN_BID", 0),      // "Bieden vanaf € 0"
		bid("b-none", "FAST_BID", 0),     // "Bieden"
		bid("b-half", "MIN_BID", 15000),  // under half the usual fixed price
		bid("b-cheap", "FIXED", 23000),   // buy-now under the max
	)
	game := bid("b-game", "MIN_BID", 0)
	game.Product.Title = "PS5 games"
	stale := bid("b-stale", "MIN_BID", 0)
	stale.LastSeenMS = now.Add(-time.Hour).UnixMilli()
	rows = append(rows, game, stale)
	AssessDeals(rows, c, now, i18n.EN)
	byID := map[string]Deal{}
	for _, d := range rows {
		byID[d.Product.ID] = d
	}
	for id, want := range map[string]struct{ low, reach bool }{
		"b-start": {false, true}, "b-high": {false, false}, "b-zero": {true, true}, "b-none": {true, true}, "b-half": {true, true},
		"b-game": {true, false}, "b-stale": {true, false},
	} {
		d := byID[id]
		if d.Bid == nil || d.Bid.LowStart != want.low || d.Bid.InReach != want.reach {
			t.Errorf("%s: bid %+v, want low %v, in reach %v (warnings %v)", id, d.Bid, want.low, want.reach, d.Facts.Warnings)
			continue
		}
		if d.AtTarget || d.GoodDeal || d.MedianCents != nil {
			t.Errorf("%s: a bid listing at the max, a good deal or compared: %+v", id, d)
		}
		if id != "b-game" && (d.Bid.FixedMedianCents == nil || *d.Bid.FixedMedianCents != 41000) {
			t.Errorf("%s: usual fixed price %v, want 41000", id, d.Bid.FixedMedianCents)
		}
	}
	if !byID["b-zero"].Facts.Eligible || byID["b-game"].Facts.Eligible {
		t.Fatal("a € 0 start rejected, or a game let through")
	}
	if cheap := byID["b-cheap"]; cheap.Bid != nil || !cheap.AtTarget {
		t.Fatalf("buy-now under the max: %+v", cheap)
	}
	// The bid listings didn't change the buy-now median.
	if d := byID["m0"]; d.MedianCents == nil || *d.MedianCents != 41500 || d.ComparableN != 6 {
		t.Fatalf("buy-now comparison: median %v of %d", d.MedianCents, d.ComparableN)
	}
	if AlertMatches(c, byID["b-start"].Product) {
		t.Fatal("a bid listing alerted")
	}
	c.Notifications.AllowedPriceTypes = []string{"FIXED", "MIN_BID"}
	if AlertMatches(c, byID["b-start"].Product) {
		t.Fatal("a bid listing alerted in price-first mode")
	}
	SortDeals(rows)
	if rows[0].Product.ID != "b-cheap" {
		t.Fatalf("first deal %s, want the buy-now one", rows[0].Product.ID)
	}
	seenBid := false
	for _, d := range rows {
		if !d.Facts.Eligible || d.Stale {
			break
		}
		if d.Bid != nil {
			seenBid = true
		} else if seenBid {
			t.Fatalf("buy-now %s after a bid listing", d.Product.ID)
		}
	}
}

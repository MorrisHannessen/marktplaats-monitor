package deals

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
)

func priceProducts() []marktplaats.Product {
	products := []marktplaats.Product{}
	for i, price := range []int64{10000, 11000, 12000, 13000, 14000, 999999} {
		products = append(products, marktplaats.Product{ID: fmt.Sprintf("m%d", i), Title: "Mac mini M2 256GB gebruikt", PriceCents: ptr(price), PriceType: "FIXED", URL: fmt.Sprintf("https://www.marktplaats.nl/v/m%d", i)})
	}
	return products
}
func TestPriceCheckRangesAndEvidence(t *testing.T) {
	products := priceProducts()
	products = append(products, products[0])
	for i, title := range []string{"Mac mini M2 hoes", "Mac mini M2 256GB kapot", "Mac mini M2 256GB gebruikt"} {
		p := products[0]
		p.ID = fmt.Sprintf("mextra%d", i)
		p.Title = title
		if i == 2 {
			p.Promoted = true
		}
		products = append(products, p)
	}
	// Left out: the duplicate, the case and the broken one. The promoted one counts.
	view := AssessPriceCheck("Mac mini M2", products, time.Now())
	if view.Excluded != 3 || len(view.Groups) != 1 {
		t.Fatalf("unexpected exclusions/groups: %+v", view)
	}
	g := view.Groups[0]
	if g.Outliers != 1 || len(g.Items) != 6 || g.Items[1].ID != "mextra2" || g.Median == nil || *g.Median != 11500 {
		t.Fatalf("bad evidence: %+v", g)
	}
	if g.Common.Low != 10250 || g.Common.High != 12750 {
		t.Fatalf("bad common range: %+v", g.Common)
	}
	if len(g.Ranges) != 3 || g.Ranges[0].Low != 6900 || g.Ranges[0].High != 8625 || g.Ranges[1].High != 10350 || g.Ranges[2].High != 11500 {
		t.Fatalf("bad ranges: %+v", g.Ranges)
	}
}

// Tiers and memory sizes keep products apart; the condition doesn't, so a
// sealed one counts with the used ones.
func TestPriceCheckSeparatesVariantsAndWithholdsThinEstimates(t *testing.T) {
	products := priceProducts()[:4]
	p := products[0]
	p.ID = "m512"
	p.Title = "Mac mini M2 512GB gebruikt"
	products = append(products, p)
	p.ID = "mpro"
	p.Title = "Mac mini M2 Pro 256GB gebruikt"
	products = append(products, p)
	p.ID = "mnew"
	p.Title = "Mac mini M2 256GB sealed"
	products = append(products, p)
	view := AssessPriceCheck("Mac mini M2", products, time.Now())
	labels := []string{}
	for _, g := range view.Groups {
		labels = append(labels, fmt.Sprintf("%s:%d", g.Label, len(g.Items)))
	}
	if fmt.Sprint(labels) != "[Mac mini M2 · 256gb:5 Mac mini M2 · 512gb:1 Mac mini M2 · pro · 256gb:1]" {
		t.Fatalf("groups: %v", labels)
	}
	if view.Groups[0].Median == nil {
		t.Fatalf("no estimate for five listings: %+v", view.Groups[0])
	}
	for _, g := range view.Groups[1:] {
		if g.Median != nil || len(g.Ranges) != 0 || g.Note == "" {
			t.Fatalf("invented estimate: %+v", g)
		}
	}
	if len(AssessPriceCheck("nothing", nil, time.Now()).Groups) != 0 {
		t.Fatal("expected empty result")
	}
}

// Consoles that don't say which version they are share one group, with a
// price of its own, after the versions.
func TestPriceCheckUnknownConsoleVersions(t *testing.T) {
	products := priceProducts()
	for i := range products {
		products[i].Title = "PS5 console gebruikt"
		products[i].PriceCents = ptr(*products[i].PriceCents * 4)
	}
	for i, title := range []string{"PS5 Slim Disc", "PS5 Slim Disc 1TB", "PS5 Slim disc + 2 controllers", "PS5 Slim Disc zgan", "PS5 Slim disc editie"} {
		products = append(products, marktplaats.Product{ID: fmt.Sprintf("d%d", i), Title: title, PriceCents: ptr(int64(40000)), PriceType: "FIXED"})
	}
	view := AssessPriceCheck("ps5", products, time.Now())
	if len(view.Groups) != 2 || view.Groups[0].Label != "PS5 Slim · Disc" || len(view.Groups[0].Items) != 5 || view.Groups[0].Median == nil {
		t.Fatalf("versions: %+v", view.Groups)
	}
	unknown := view.Groups[1]
	if unknown.Label != "Version unknown" || unknown.LabelKey != "pricecheck.group.unknown" || unknown.Median == nil || *unknown.Median != 48000 {
		t.Fatalf("unknown version: %+v", unknown)
	}
}

// The search for "ps5" of 2026-11-15: 100 listings, 81 of them bid
// listings, and titles that say more than the version. "ps5" and
// "playstation 5" are the same search.
func TestPriceCheckPS5Search(t *testing.T) {
	b, err := os.ReadFile("testdata/ps5-search.json")
	if err != nil {
		t.Fatal(err)
	}
	var products []marktplaats.Product
	if err := json.Unmarshal(b, &products); err != nil {
		t.Fatal(err)
	}
	summary := func(c PriceCheck) string {
		out := fmt.Sprintf("excluded %d", c.Excluded)
		for _, g := range c.Groups {
			median := "none"
			if g.Median != nil {
				median = fmt.Sprint(*g.Median)
			}
			out += fmt.Sprintf(" | %s: %d priced, %d without, median %s", g.Label, len(g.Items), len(g.Unpriced), median)
		}
		return out
	}
	view := AssessPriceCheck("ps5", products, time.Now())
	if long := AssessPriceCheck("playstation 5", products, time.Now()); summary(long) != summary(view) {
		t.Fatalf("ps5 and playstation 5 differ:\n%s\n%s", summary(view), summary(long))
	}
	t.Log(summary(view))
	listed := 0
	byLabel := map[string]PriceGroup{}
	for _, g := range view.Groups {
		listed += len(g.Items) + len(g.Unpriced) + g.Outliers
		byLabel[g.Label] = g
	}
	if listed < 65 {
		t.Fatalf("only %d of 100 listings used: %s", listed, summary(view))
	}
	for _, label := range []string{"PS5 Slim · Digital", "PS5 Slim · Disc", "Version unknown"} {
		if g, ok := byLabel[label]; !ok || g.Median == nil {
			t.Fatalf("no price for %s: %s", label, summary(view))
		}
	}
	if last := view.Groups[len(view.Groups)-1]; last.LabelKey != unknownVersion {
		t.Fatalf("unknown version not last: %s", summary(view))
	}
	// Not consoles, or not a PS5: a PS4, a PS3, a stand, a wall mount and an SSD.
	for _, g := range view.Groups {
		for _, it := range slices.Concat(g.Items, g.Unpriced) {
			for _, other := range []string{"m1004", "m1009", "m1078", "m1083", "m1093", "m1095"} {
				if it.ID == other {
					t.Fatalf("%s %q is in %s", it.ID, it.Title, g.Label)
				}
			}
			switch it.PriceType {
			case "FIXED":
				if it.BidState != "" {
					t.Fatalf("fixed price with bids: %+v", it)
				}
			case "MIN_BID", "FAST_BID":
				if it.BidState != BidsUnread {
					t.Fatalf("bid listing without bid state: %+v", it)
				}
			}
		}
		for _, it := range g.Unpriced {
			if it.PriceType != "FAST_BID" {
				t.Fatalf("unpriced %+v", it)
			}
		}
	}
	// Alerts stay strict: a bid listing is no deal, nor an unclear title.
	for _, p := range products {
		if p.ID == "m1058" && classifyDeal(p, marktplaats.SearchConfig{Query: "ps5"}).Eligible {
			t.Fatalf("alert rules took %q", p.Title)
		}
	}
}

func TestPriceCheckExtrasAndBids(t *testing.T) {
	products := []marktplaats.Product{
		{ID: "a", Title: "PS5 Slim Disc + 2 controllers + 3 games", PriceCents: ptr(int64(45000)), PriceType: "MIN_BID"},
		{ID: "b", Title: "PS5 Slim Disc met headset", PriceCents: ptr(int64(40000)), PriceType: "FIXED"},
		{ID: "c", Title: "PS5 Slim Disc (2TB Samsung 990 PRO) zonder controller", PriceType: "FAST_BID"},
		{ID: "d", Title: "PS5 Slim Disc", PriceCents: ptr(int64(1000)), PriceType: "MIN_BID"},          // bidding starts at € 10: listed, not counted
		{ID: "e", Title: "PS5 Slim Disc", PriceCents: ptr(int64(40000)), PriceType: "SEE_DESCRIPTION"}, // no price at all
	}
	view := AssessPriceCheck("ps5", products, time.Now())
	if len(view.Groups) != 1 || view.Excluded != 1 {
		t.Fatalf("%+v", view)
	}
	g := view.Groups[0]
	tags := func(items []PriceItem) string {
		out := ""
		for _, it := range items {
			texts := []string{}
			for _, e := range it.Extras {
				texts = append(texts, e.Text)
			}
			out += fmt.Sprintf("%s%v ", it.ID, texts)
		}
		return out
	}
	if got := tags(g.Items) + "/ " + tags(g.Unpriced); got != "b[headset] a[2 controllers 3 games] / c[no controller] d[] " {
		t.Fatal(got)
	}
	view.Localize(i18n.NL)
	if got := view.Groups[0].Unpriced[0].Extras[0].Text; got != "geen controller" {
		t.Fatal(got)
	}

	// The bids: highest first, then newest; at most MaxBidsShown.
	it := view.BidItems()
	if len(it) != 3 || it[0].ID != "a" || it[1].ID != "c" || it[2].ID != "d" {
		t.Fatalf("bid items: %+v", it)
	}
	day := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	bids := []marktplaats.Bid{{Cents: 30000, At: day}, {Cents: 38000, At: day.Add(-time.Hour)}, {Cents: 38000, At: day}}
	for i := range 10 {
		bids = append(bids, marktplaats.Bid{Cents: int64(1000 + i), At: day})
	}
	it[0].SetBids(bids)
	if it[0].BidState != BidsRead || it[0].BidCount != 13 || len(it[0].Bids) != MaxBidsShown || it[0].Bids[0] != (Bid{38000, day.UnixMilli()}) || it[0].Bids[1].AtMS != day.Add(-time.Hour).UnixMilli() {
		t.Fatalf("bids: %+v", it[0])
	}
	if view.Groups[0].Items[1].BidCount != 13 {
		t.Fatal("SetBids changed a copy")
	}
	it[1].SetBids(nil)
	if it[1].BidState != BidsRead || it[1].Bids == nil || it[1].BidCount != 0 {
		t.Fatalf("no bids: %+v", it[1])
	}
}

// Counts after the console name are what comes with it; before it, they are
// what is for sale.
func TestPriceCheckBundleCountsAndControllers(t *testing.T) {
	products := []marktplaats.Product{}
	for i, title := range []string{"PS5 Slim Disc 1 controller", "PS5 Slim Disc, 2 originele dualsense draadloze controllers", "2 Sony DualSense controllers PS5", "4 games PS5", "PS5 controller", "PS5 Slim Disc (model CFI-2016)"} {
		products = append(products, marktplaats.Product{ID: fmt.Sprintf("m%d", i), Title: title, PriceCents: ptr(int64(40000)), PriceType: "FIXED"})
	}
	view := AssessPriceCheck("ps5", products, time.Now())
	ids := []string{}
	for _, g := range view.Groups {
		for _, it := range g.Items {
			ids = append(ids, it.ID)
		}
	}
	slices.Sort(ids)
	if fmt.Sprint(ids) != "[m0 m1 m5]" || view.Excluded != 3 {
		t.Fatalf("kept %v, excluded %d", ids, view.Excluded)
	}
}

// With five fixed prices to compare, a bid listing that starts below half
// their median is listed, not counted.
func TestPriceCheckLowBidStarts(t *testing.T) {
	products := priceProducts()[:5] // 100 to 140
	products = append(products,
		marktplaats.Product{ID: "low", Title: "Mac mini M2 256GB", PriceCents: ptr(int64(5000)), PriceType: "MIN_BID"},
		marktplaats.Product{ID: "fair", Title: "Mac mini M2 256GB", PriceCents: ptr(int64(9000)), PriceType: "MIN_BID"})
	g := AssessPriceCheck("Mac mini M2", products, time.Now()).Groups[0]
	if len(g.Items) != 6 || len(g.Unpriced) != 1 || g.Unpriced[0].ID != "low" || g.Unpriced[0].BidState != BidsUnread {
		t.Fatalf("%+v", g)
	}
}

// A check whose scraper stopped while reading bids no longer waits for them
// when it is read later.
func TestEndBidWait(t *testing.T) {
	view := AssessPriceCheck("ps5", []marktplaats.Product{{ID: "a", Title: "PS5 Slim Disc", PriceType: "FAST_BID"}}, time.Now())
	view.BidItems()[0].BidState, view.BidsWaiting = BidsWaiting, true
	raw, _ := json.Marshal(view)
	var ended PriceCheck
	if err := json.Unmarshal(EndBidWait(raw), &ended); err != nil || ended.BidsWaiting || ended.BidItems()[0].BidState != BidsUnread {
		t.Fatalf("%+v %v", ended, err)
	}
	if got := EndBidWait(json.RawMessage(`not json`)); string(got) != "not json" {
		t.Fatal(string(got))
	}
}

// The result is stored with stable kinds and note keys, and read in the
// reader's language.
func TestPriceCheckKindsAndLanguages(t *testing.T) {
	view := AssessPriceCheck("Mac mini M2", priceProducts(), time.Now())
	g := view.Groups[0]
	kinds := []string{}
	for _, r := range g.Ranges {
		kinds = append(kinds, r.Kind)
	}
	if g.Common.Kind != "common" || fmt.Sprint(kinds) != "[lowball good_deal fair]" {
		t.Fatalf("kinds: %v %+v", kinds, g.Common)
	}
	// Stored in English, as before.
	if g.Common.Label != "Common asking prices" || g.Ranges[0].Label != "Lowball" || g.Ranges[0].Explanation != "60–75% of the median. An ambitious opening offer; expect rejection or a counteroffer." ||
		g.Ranges[1].Label != "Good deal" || g.Ranges[2].Explanation != "90–100% of the median. Close to typical asking prices in this sample." {
		t.Fatalf("English: %+v %+v", g.Common, g.Ranges)
	}
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	var nl PriceCheck
	if err := json.Unmarshal(LocalizePriceCheck(raw, i18n.NL), &nl); err != nil {
		t.Fatal(err)
	}
	r := nl.Groups[0].Ranges
	if nl.Groups[0].Common.Label != "Gangbare vraagprijzen" || r[0].Kind != "lowball" || r[0].Label != "Bod" || r[1].Label != "Goede deal" || r[2].Label != "Eerlijke prijs" ||
		r[0].Explanation != "60–75% van de mediaan. Een scherp eerste bod; reken op nee of een tegenbod." ||
		r[1].Explanation != "75–90% van de mediaan. Korting, met ruimte om te onderhandelen." ||
		r[2].Explanation != "90–100% van de mediaan. Dicht bij wat anderen vragen." {
		t.Fatalf("Dutch: %+v %+v", nl.Groups[0].Common, r)
	}
	if r[0].Low != g.Ranges[0].Low || r[2].High != g.Ranges[2].High || len(nl.Groups[0].Items) != len(g.Items) || nl.Query != view.Query {
		t.Fatal("localizing changed the numbers")
	}
	if nl.Groups[0].Items[0].ID != g.Items[0].ID || nl.Groups[0].Items[0].URL != g.Items[0].URL || *nl.Groups[0].Items[0].PriceCents != *g.Items[0].PriceCents {
		t.Fatalf("localizing changed the listings: %+v", nl.Groups[0].Items[0])
	}

	thin := AssessPriceCheck("Mac mini M2", priceProducts()[:3], time.Now())
	if thin.Groups[0].NoteKey != "pricecheck.note.too_few" || thin.Groups[0].Note != "At least 5 matching listings are needed. Try a more common model name, or check again later." {
		t.Fatalf("%+v", thin.Groups[0])
	}
	thin.Localize(i18n.NL)
	if thin.Groups[0].Note != "We hebben minstens 5 passende advertenties nodig. Probeer een gangbare modelnaam, of check later opnieuw." {
		t.Fatal(thin.Groups[0].Note)
	}
	consoles := priceProducts()
	for i := range consoles {
		consoles[i].Title = "PS5 console gebruikt"
	}
	console := AssessPriceCheck("ps5", consoles, time.Now())
	console.Localize(i18n.NL)
	if console.Groups[0].Label != "Versie onbekend" {
		t.Fatal(console.Groups[0].Label)
	}
	if got := LocalizePriceCheck(json.RawMessage(`not json`), i18n.NL); string(got) != "not json" {
		t.Fatal(string(got))
	}
}

package deals

import (
	"math"
	"slices"
	"sort"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
)

// A trial of the deal rules: what a set of rules makes of the listings one
// product saw in the last days, for the admin's Dealregels page. It reads
// only what is stored; nothing is saved, alerted or searched.

// Trial is what one set of rules makes of a product's listings.
type Trial struct {
	// Seen: the listings of the last ComparisonWindow; Product: the ones that
	// are the product (no other product, accessory or game); Priced: the
	// ones with a market price; Deals: good deals or at the max.
	Seen    int `json:"seen"`
	Product int `json:"product"`
	Priced  int `json:"priced"`
	Deals   int `json:"deals"`
	// Days is how many days the listings span, 1 to 7; PerDay is Deals over it.
	Days   float64 `json:"days"`
	PerDay float64 `json:"per_day"`
	// Effects: what each rule did, by the rule's JSON name (see trialEffects).
	Effects map[string]int `json:"effects"`
	// Words: per word list (wanted, damage, rental, accessory_words) how many
	// listings each word left out; Kinds the same per accessory kind.
	Words map[string]map[string]int `json:"words"`
	Kinds map[string]int            `json:"kinds"`
	// Examples: up to three listings a word or kind left out, keyed
	// "list:word" ("damage:kapot", "accessories:games").
	Examples map[string][]TrialListing `json:"examples"`
	// Market is the biggest group of comparable listings, for the ruler.
	Market *TrialMarket `json:"market"`

	deals map[string]TrialListing
}

// TrialListing is a listing as the trial shows it.
type TrialListing struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	URL         string `json:"url"`
	PriceCents  int64  `json:"price_cents"`
	FirstSeenMS int64  `json:"first_seen_ms"`
}

// TrialMarket is one group of comparable listings: their prices, cheapest
// first, and the median of them all.
type TrialMarket struct {
	Prices      []int64 `json:"prices"`
	MedianCents int64   `json:"median_cents"`
}

const (
	trialExamples    = 3
	trialMarketLimit = 300
)

func trialListing(d Deal) TrialListing {
	out := TrialListing{ID: d.Product.ID, Title: d.Product.Title, URL: d.Product.URL, FirstSeenMS: d.FirstSeenMS}
	if d.Product.PriceCents != nil {
		out.PriceCents = *d.Product.PriceCents
	}
	return out
}

// TryRules runs cfg with rules over list as if every listing was on sale
// now, so it shows what the rules make of the whole window and not only of
// the last minutes. list is not changed.
func TryRules(list []Deal, cfg config.Config, rules config.DealRules, now time.Time) Trial {
	cfg.Rules = rules
	tried := make([]Deal, len(list))
	oldest := now
	fresh := 0
	for i, d := range list {
		if now.Sub(time.UnixMilli(d.LastSeenMS)) <= Freshness(rules) {
			fresh++
		}
		d.LastSeenMS = now.UnixMilli()
		d.ListingCheck, d.SellerCheck, d.AICheck = nil, nil, nil
		tried[i] = d
		if first := time.UnixMilli(d.FirstSeenMS); first.Before(oldest) {
			oldest = first
		}
	}
	AssessDeals(tried, cfg, now, i18n.Default)
	t := Trial{Seen: len(tried), Effects: map[string]int{"fresh": fresh}, Words: map[string]map[string]int{}, Kinds: map[string]int{},
		Examples: map[string][]TrialListing{}, deals: map[string]TrialListing{}}
	for _, list := range []string{"wanted", "wanted_text", "damage", "rental", "accessory_words"} {
		t.Words[list] = map[string]int{}
	}
	example := func(key string, d Deal) {
		if len(t.Examples[key]) < trialExamples {
			t.Examples[key] = append(t.Examples[key], trialListing(d))
		}
	}
	countWords := func(list string, words []string, d Deal) {
		for _, word := range words {
			t.Words[list][word]++
			example(list+":"+word, d)
		}
	}
	groups := map[string][]int64{}
	for _, d := range tried {
		p := d.Product
		title, body := marktplaats.ListingText(p.Title), marktplaats.ListingText(p.Description)
		text := title + " " + body
		if !d.Facts.ProductMismatch {
			t.Product++
		}
		if d.MedianCents != nil {
			t.Priced++
		}
		if d.Facts.Eligible && (d.GoodDeal || d.AtTarget) {
			t.Deals++
			t.deals[p.ID] = trialListing(d)
		}
		if d.GoodDeal {
			t.Effects["good_deal"]++
		}
		if p.Promoted {
			t.Effects["promoted"]++
		}
		if p.PriceType == "MIN_BID" && p.PriceCents != nil && *p.PriceCents > rules.FakePriceCents {
			t.Effects["bid_from"]++
		}
		if p.PriceType == "MIN_BID" && (p.PriceCents == nil || *p.PriceCents <= rules.FakePriceCents) {
			t.Effects["fake_price"]++
		}
		for _, w := range d.Facts.warnings {
			switch w.key {
			case "deals.warning.placeholder_price":
				t.Effects["fake_price"]++
			case "deals.warning.far_below":
				t.Effects["too_good"]++
			case "deals.warning.wanted":
				t.Effects["wanted"]++
				inTitle, inText := wantedHits(title, text, rules)
				countWords("wanted", inTitle, d)
				countWords("wanted_text", inText, d)
			case "deals.warning.damage":
				t.Effects["damage"]++
				countWords("damage", WordHits(notDamaged(text), rules.Damage), d)
			case "deals.warning.price_kind":
				if hits := WordHits(text, rules.Rental); len(hits) > 0 {
					t.Effects["rental"]++
					countWords("rental", hits, d)
				}
			case "deals.warning.related_main", "deals.warning.related_only":
				t.Effects["accessories"]++
				if d.Facts.kind == "words" {
					countWords("accessory_words", d.Facts.kindWords, d)
				} else if d.Facts.kind != "" {
					t.Kinds[d.Facts.kind]++
					example("accessories:"+d.Facts.kind, d)
				}
			}
		}
		if d.Facts.Eligible && d.Facts.Comparison != "" && Priced(p, rules) && (rules.CountPromoted || !p.Promoted) {
			groups[d.Facts.Comparison] = append(groups[d.Facts.Comparison], *p.PriceCents)
		}
	}
	// A group has a market price once it holds one more than the minimum:
	// each listing is compared with the others.
	var biggest []int64
	for _, prices := range groups {
		t.Effects["groups"]++
		if len(prices) > rules.MinComparables {
			t.Effects["groups_enough"]++
		}
		if len(prices) > len(biggest) {
			biggest = prices
		}
	}
	if len(biggest) > rules.MinComparables {
		prices := slices.Clone(biggest)
		slices.Sort(prices)
		median := prices[len(prices)/2]
		if len(prices)%2 == 0 {
			median = prices[len(prices)/2-1] + (prices[len(prices)/2]-prices[len(prices)/2-1])/2
		}
		t.Market = &TrialMarket{Prices: prices[:min(len(prices), trialMarketLimit)], MedianCents: median}
	}
	t.Effects["chance"] = chances(tried, cfg, rules, now)
	t.Days = math.Round(min(ComparisonWindow.Hours()/24, max(1, now.Sub(oldest).Hours()/24))*10) / 10
	t.PerDay = float64(t.Deals) / t.Days
	return t
}

// chances counts the Biedkans listings as the dashboard picks them
// (frontend/src/Bids.tsx) from its market: comparable listings on sale above
// the max for at least rules.ChanceDays, not reserved or promoted, where the
// offer, in whole fives, is not under the floor.
func chances(list []Deal, cfg config.Config, rules config.DealRules, now time.Time) int {
	if cfg.Notifications.MaxPrice == nil {
		return 0
	}
	limit := int64(*cfg.Notifications.MaxPrice)
	n := 0
	for _, d := range list {
		p := d.Product
		if !d.Facts.Eligible || d.Facts.Comparison == "" || d.Bid != nil || p.Reserved || p.Promoted || !Priced(p, rules) || *p.PriceCents <= limit ||
			now.Sub(time.UnixMilli(d.FirstSeenMS)) < time.Duration(rules.ChanceDays)*24*time.Hour {
			continue
		}
		offer := min(limit, *p.PriceCents*int64(100-rules.ChanceOfferPercent)/100) / 500 * 500
		if offer*100 >= *p.PriceCents*int64(rules.ChanceFloorPercent) {
			n++
		}
	}
	return n
}

// TrialChanges are the listings that become a deal under the new rules, and
// the ones that stop being one, cheapest first.
type TrialChanges struct {
	New  []TrialListing `json:"new"`
	Gone []TrialListing `json:"gone"`
}

const trialChangesLimit = 8

// Changes compares the deals of two trials of the same listings.
func Changes(before, after Trial) TrialChanges {
	diff := func(a, b Trial) []TrialListing {
		out := []TrialListing{}
		for id, l := range a.deals {
			if _, ok := b.deals[id]; !ok {
				out = append(out, l)
			}
		}
		sort.Slice(out, func(i, j int) bool {
			return out[i].PriceCents < out[j].PriceCents || out[i].PriceCents == out[j].PriceCents && out[i].ID < out[j].ID
		})
		return out[:min(len(out), trialChangesLimit)]
	}
	return TrialChanges{New: diff(after, before), Gone: diff(before, after)}
}

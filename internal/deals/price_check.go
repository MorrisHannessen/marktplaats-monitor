package deals

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
)

// A price check is stored once and read in the reader's language: Kind,
// NoteKey, LabelKey and an Extra's Key don't change with the language; Label,
// Explanation, Note and an Extra's Text are filled in by Localize.
type PriceRange struct {
	Kind        string `json:"kind"` // common, lowball, good_deal or fair
	Label       string `json:"label"`
	Low         int64  `json:"low_cents"`
	High        int64  `json:"high_cents"`
	Explanation string `json:"explanation"`
}
type PriceGroup struct {
	Label string `json:"label"`
	// LabelKey is set for a group whose label is a text of the catalog:
	// pricecheck.group.unknown, the listings that don't say which version of
	// the console they are.
	LabelKey string `json:"label_key,omitempty"`
	// Items have an amount: a fixed price or "Bieden vanaf". The usual price
	// is theirs, without the Outliers.
	Items []PriceItem `json:"items"`
	// Unpriced are the bid listings without an amount ("Bieden"): listed
	// with their bids, but not part of the usual price.
	Unpriced []PriceItem  `json:"unpriced"`
	Outliers int          `json:"outliers"`
	Median   *int64       `json:"median_cents"`
	Common   *PriceRange  `json:"common"`
	Ranges   []PriceRange `json:"ranges"`
	Note     string       `json:"note"`
	NoteKey  string       `json:"note_key,omitempty"`
}

// PriceItem is one listing of a price check: the listing, what the seller
// says comes with it, and for a bid listing its bids.
type PriceItem struct {
	marktplaats.Product
	Extras []Extra `json:"extras"`
	// BidState is empty for a fixed price. A bid listing's is BidsWaiting
	// until the scraper has read its page, then BidsRead, or BidsUnread when
	// it didn't: too many bid listings, a page that failed, or no scraper
	// that reads listing pages.
	BidState string `json:"bid_state,omitempty"`
	// Bids are the highest at most MaxBidsShown, highest first; BidCount is
	// how many the listing had.
	Bids     []Bid `json:"bids,omitempty"`
	BidCount int   `json:"bid_count,omitempty"`
}

const (
	BidsWaiting = "waiting"
	BidsRead    = "read"
	BidsUnread  = "unread"
)

// MaxBidsShown is how many bids a price check keeps of a listing.
const MaxBidsShown = 8

// Bid is one bid on a listing: the amount and when. Who bid is not kept.
type Bid struct {
	Cents int64 `json:"cents"`
	AtMS  int64 `json:"at_ms"`
}

// SetBids gives a bid listing its bids, highest first.
func (it *PriceItem) SetBids(bids []marktplaats.Bid) {
	sorted := append([]marktplaats.Bid(nil), bids...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Cents != sorted[j].Cents {
			return sorted[i].Cents > sorted[j].Cents
		}
		return sorted[i].At.After(sorted[j].At)
	})
	it.BidState, it.BidCount, it.Bids = BidsRead, len(sorted), []Bid{}
	for _, b := range sorted[:min(len(sorted), MaxBidsShown)] {
		it.Bids = append(it.Bids, Bid{Cents: b.Cents, AtMS: b.At.UnixMilli()})
	}
}

// Extra is something the seller says comes with the listing, as a short tag:
// "2 controllers", "headset". Count and Item are set for the keys that use
// them.
type Extra struct {
	Key   string `json:"key"`
	Count int    `json:"count,omitempty"`
	Item  string `json:"item,omitempty"`
	Text  string `json:"text"`
}

func extrasOf(f DealFacts) []Extra {
	out := []Extra{}
	for _, m := range f.extras {
		e := Extra{Key: m.key}
		switch m.key {
		case "deals.extra.count":
			e.Count, _ = m.args[0].(int)
			e.Item, _ = m.args[1].(string)
		case "deals.extra.item":
			e.Item, _ = m.args[0].(string)
		}
		out = append(out, e)
	}
	return out
}

func (e *Extra) localize(lang i18n.Lang) {
	switch e.Key {
	case "deals.extra.count":
		noun := e.Item
		if e.Count == 1 {
			noun = strings.TrimSuffix(noun, "s")
		}
		e.Text = fmt.Sprintf("%d %s", e.Count, noun)
	case "deals.extra.item":
		e.Text = e.Item
		if e.Item == "stuur" && lang == i18n.EN {
			e.Text = "wheel"
		}
	case "deals.extra.bundle":
		e.Text = i18n.T(lang, "pricecheck.extra.bundle")
	case "deals.extra.no_controller":
		e.Text = i18n.T(lang, "pricecheck.extra.no_controller")
	default:
		e.Text = ""
	}
}

// The offer ranges, as percentages of the median.
var priceRanges = []struct {
	kind      string
	low, high int64
}{{"lowball", 60, 75}, {"good_deal", 75, 90}, {"fair", 90, 100}}

// Localize writes the ranges' labels and explanations, the notes and the
// tags in lang.
func (c *PriceCheck) Localize(lang i18n.Lang) {
	for i := range c.Groups {
		g := &c.Groups[i]
		if g.LabelKey != "" {
			g.Label = i18n.T(lang, g.LabelKey)
		}
		if g.Common != nil && g.Common.Kind == "common" {
			g.Common.Label = i18n.T(lang, "pricecheck.common")
		}
		for j := range g.Ranges {
			r := &g.Ranges[j]
			for _, kind := range priceRanges {
				if r.Kind == kind.kind {
					r.Label = i18n.T(lang, "pricecheck."+kind.kind)
					r.Explanation = i18n.T(lang, "pricecheck."+kind.kind+".explanation", kind.low, kind.high)
				}
			}
		}
		switch g.NoteKey {
		case "":
		case "pricecheck.note.too_few":
			g.Note = i18n.T(lang, g.NoteKey, minComparables)
		default:
			g.Note = i18n.T(lang, g.NoteKey)
		}
		for _, items := range [][]PriceItem{g.Items, g.Unpriced} {
			for j := range items {
				for k := range items[j].Extras {
					items[j].Extras[k].localize(lang)
				}
			}
		}
	}
}

// LocalizePriceCheck returns a stored price check result in lang. A result
// it can't read is returned as it is.
func LocalizePriceCheck(raw json.RawMessage, lang i18n.Lang) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var c PriceCheck
	if json.Unmarshal(raw, &c) != nil {
		return raw
	}
	c.Localize(lang)
	out, err := json.Marshal(c)
	if err != nil {
		return raw
	}
	return out
}

type PriceCheck struct {
	Query     string       `json:"query"`
	CheckedMS int64        `json:"checked_ms"`
	Fetched   int          `json:"fetched"`
	Excluded  int          `json:"excluded"`
	Groups    []PriceGroup `json:"groups"`
	// BidsWaiting means the scraper is still reading the bids of the bid
	// listings: the page asks for the check again until it is false.
	BidsWaiting bool `json:"bids_waiting"`
}

// StopWaitingForBids marks the bid listings whose bids weren't read as
// unread, and the check as no longer waiting for bids.
func (c *PriceCheck) StopWaitingForBids() {
	for _, it := range c.BidItems() {
		if it.BidState == BidsWaiting {
			it.BidState = BidsUnread
		}
	}
	c.BidsWaiting = false
}

// EndBidWait is StopWaitingForBids on a stored result, for a check whose
// scraper stopped before it had read the bids (a restart, a lost database
// connection). A result it can't read, or that waits for nothing, is returned
// as it is.
func EndBidWait(raw json.RawMessage) json.RawMessage {
	var c PriceCheck
	if len(raw) == 0 || json.Unmarshal(raw, &c) != nil || !c.BidsWaiting {
		return raw
	}
	c.StopWaitingForBids()
	out, err := json.Marshal(c)
	if err != nil {
		return raw
	}
	return out
}

// BidItems returns the bid listings of c, in the order the page shows them:
// group by group, the ones with an amount first.
func (c *PriceCheck) BidItems() []*PriceItem {
	out := []*PriceItem{}
	for i := range c.Groups {
		for _, items := range [][]PriceItem{c.Groups[i].Items, c.Groups[i].Unpriced} {
			for j := range items {
				if items[j].BidState != "" {
					out = append(out, &items[j])
				}
			}
		}
	}
	return out
}

// Interpolated quartiles in integer cents; no floating-point money arithmetic.
func priceQuantile(prices []int64, percent int) int64 {
	position := (len(prices) - 1) * percent
	i, remainder := position/100, int64(position%100)
	if i+1 == len(prices) {
		return prices[i]
	}
	return prices[i] + (prices[i+1]-prices[i])*remainder/100
}

// unknownVersion is the label key of the consoles that don't say which
// version they are.
const unknownVersion = "pricecheck.group.unknown"

// priceGroupLabel is the group a listing is compared in. A console is
// compared by its version only: storage, condition and what comes with it
// would split the listings into groups too small to tell a price. Other
// products keep apart the tiers and memory sizes the title names, as those
// change the price a lot ("iPhone 13 Pro 256GB").
func priceGroupLabel(f DealFacts, title, query string) (label, key string) {
	if f.Family == "other" {
		parts := []string{f.Model}
		for _, tier := range []string{"pro", "max", "ultra", "plus", "mini", "air"} {
			if marktplaats.HasPattern(title, `\b`+tier+`\b`) && !marktplaats.HasPattern(query, `\b`+tier+`\b`) {
				parts = append(parts, tier)
			}
		}
		memory := marktplaats.CachedRegexp(`\b\d+(?:[.,]\d+)?\s*(?:tb|gb)\b`).FindAllString(title, -1)
		for i := range memory {
			memory[i] = strings.ReplaceAll(strings.ReplaceAll(memory[i], " ", ""), ",", ".")
		}
		sort.Strings(memory)
		if len(memory) > 0 {
			parts = append(parts, strings.Join(memory, " / "))
		}
		return strings.Join(parts, " · "), ""
	}
	if strings.Contains(f.Model, "unspecified") || f.Model == "Not specified" {
		return "Version unknown", unknownVersion
	}
	switch {
	case f.Family == "ps5" && f.Model == "PS5 Pro":
		return f.Model, ""
	case f.Family == "ps5" && f.Edition == "Not specified":
		return "Version unknown", unknownVersion
	case f.Family == "ps5", f.Model == "Xbox Series X" && f.Edition == "Digital":
		return f.Model + " · " + f.Edition, ""
	}
	return f.Model, ""
}

// minBidStart is the lowest "Bieden vanaf" amount the usual price counts.
const minBidStart = 2500

// lowBidStarts moves the bid listings whose starting amount says little
// about the price to Unpriced: "Bieden vanaf € 1", and with enough fixed
// prices to compare, a start below half their median. They stay listed with
// their bids.
func lowBidStarts(g *PriceGroup) {
	fixed := []int64{}
	for _, it := range g.Items {
		if it.PriceType == "FIXED" {
			fixed = append(fixed, *it.PriceCents)
		}
	}
	floor := int64(minBidStart)
	if len(fixed) >= minComparables {
		slices.Sort(fixed)
		floor = max(floor, priceQuantile(fixed, 50)/2)
	}
	kept := g.Items[:0]
	for _, it := range g.Items {
		if it.PriceType == "MIN_BID" && *it.PriceCents < floor {
			g.Unpriced = append(g.Unpriced, it)
		} else {
			kept = append(kept, it)
		}
	}
	g.Items = kept
}

func AssessPriceCheck(query string, products []marktplaats.Product, now time.Time) PriceCheck {
	result := PriceCheck{Query: query, CheckedMS: now.UnixMilli(), Fetched: len(products), Groups: []PriceGroup{}}
	groups := map[string]*PriceGroup{}
	seen := map[string]bool{}
	for _, p := range products {
		// Promoted listings count too: a seller paying to be seen is still an
		// offer of the product, and for new consoles most offers are promoted.
		facts := classify(p, marktplaats.SearchConfig{Query: query}, classifyOptions{excludeReserved: true, priceCheck: true})
		if seen[p.ID] || !facts.Eligible {
			result.Excluded++
			continue
		}
		seen[p.ID] = true
		title := listingSubject(marktplaats.ListingText(p.Title), marktplaats.ListingText(query))
		label, key := priceGroupLabel(facts, title, marktplaats.ListingText(query))
		g := groups[label]
		if g == nil {
			g = &PriceGroup{Label: label, LabelKey: key, Items: []PriceItem{}, Unpriced: []PriceItem{}, Ranges: []PriceRange{}}
			groups[label] = g
		}
		item := PriceItem{Product: p, Extras: extrasOf(facts)}
		if isBid(p) {
			item.BidState = BidsUnread
		}
		if p.PriceType == "FAST_BID" {
			g.Unpriced = append(g.Unpriced, item)
		} else {
			g.Items = append(g.Items, item)
		}
	}
	for _, g := range groups {
		lowBidStarts(g)
		sort.Slice(g.Items, func(i, j int) bool {
			if *g.Items[i].PriceCents == *g.Items[j].PriceCents {
				return g.Items[i].ID < g.Items[j].ID
			}
			return *g.Items[i].PriceCents < *g.Items[j].PriceCents
		})
		prices := make([]int64, len(g.Items))
		for i, p := range g.Items {
			prices[i] = *p.PriceCents
		}
		if len(prices) >= minComparables {
			q1, q3 := priceQuantile(prices, 25), priceQuantile(prices, 75)
			spread := q3 - q1
			low, high := q1-spread*3/2, q3+spread*3/2
			items := make([]PriceItem, 0, len(g.Items))
			for _, p := range g.Items {
				if *p.PriceCents < low || *p.PriceCents > high {
					g.Outliers++
				} else {
					items = append(items, p)
				}
			}
			g.Items = items
			prices = prices[:0]
			for _, p := range items {
				prices = append(prices, *p.PriceCents)
			}
		}
		if len(prices) >= minComparables {
			median := priceQuantile(prices, 50)
			g.Median = &median
			g.Common = &PriceRange{Kind: "common", Low: priceQuantile(prices, 25), High: priceQuantile(prices, 75)}
			for _, r := range priceRanges {
				g.Ranges = append(g.Ranges, PriceRange{Kind: r.kind, Low: max(1, median*r.low/100), High: max(1, median*r.high/100)})
			}
		} else {
			g.NoteKey = "pricecheck.note.too_few"
		}
		result.Groups = append(result.Groups, *g)
	}
	// The versions first, the most listings first; the unknown version last.
	sort.Slice(result.Groups, func(i, j int) bool {
		a, b := result.Groups[i], result.Groups[j]
		if (a.LabelKey == unknownVersion) != (b.LabelKey == unknownVersion) {
			return b.LabelKey == unknownVersion
		}
		if len(a.Items) != len(b.Items) {
			return len(a.Items) > len(b.Items)
		}
		if len(a.Unpriced) != len(b.Unpriced) {
			return len(a.Unpriced) > len(b.Unpriced)
		}
		return a.Label < b.Label
	})
	result.Localize(i18n.EN)
	return result
}

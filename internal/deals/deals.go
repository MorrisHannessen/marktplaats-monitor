package deals

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/scam"
)

// A retained listing is not proof that the advert is still open. Keep active
// picks deliberately short-lived; observations and saved history remain stored.
// DealFreshness is the default; the deal rules set it (Freshness).
const DealFreshness = 30 * time.Minute
const ComparisonWindow = 7 * 24 * time.Hour

// minComparables is what the price checker needs; the deal rules set the
// deals' own (config.DealRules.MinComparables).
const minComparables = 5

// Listing text is evidence supplied by a seller, never a verified specification.
// These conservative rules are deliberately local: no LLM, paid service, or
// additional requests to listing pages are required to classify a result.
type DealFacts struct {
	Family          string   `json:"family"`
	Model           string   `json:"model"`
	Edition         string   `json:"edition"`
	Storage         string   `json:"storage"`
	Condition       string   `json:"condition"`
	Extras          []string `json:"extras"`
	Warnings        []string `json:"warnings"`
	Eligible        bool     `json:"eligible"`
	Comparison      string   `json:"-"`
	ExtraCount      int      `json:"-"`
	ProductMismatch bool     `json:"-"`

	// The keys behind Warnings and Extras, which are written in a language
	// by localize.
	warnings, extras []msg
	// The accessory kind that made it another product, and the admin's own
	// words that did, for a trial of the rules (TryRules).
	kind      string
	kindWords []string
}

// msg is a key of the catalog with its values.
type msg struct {
	key  string
	args []any
}

func (m msg) in(lang i18n.Lang) string { return i18n.T(lang, m.key, m.args...) }

// localize writes Warnings and Extras in lang.
func (f *DealFacts) localize(lang i18n.Lang) {
	f.Warnings, f.Extras = make([]string, 0, len(f.warnings)), make([]string, 0, len(f.extras))
	for _, w := range f.warnings {
		f.Warnings = append(f.Warnings, w.in(lang))
	}
	for _, e := range f.extras {
		f.Extras = append(f.Extras, e.in(lang))
	}
}

type Deal struct {
	Product       marktplaats.Product `json:"product"`
	Facts         DealFacts           `json:"facts"`
	FirstSeenMS   int64               `json:"first_seen_ms"`
	LastSeenMS    int64               `json:"last_seen_ms"`
	BestPrice     *int64              `json:"best_price_cents"`
	SavedAtMS     int64               `json:"saved_at_ms"`
	SavedReason   string              `json:"saved_reason"`
	AtTarget      bool                `json:"at_target"`
	GoodDeal      bool                `json:"good_deal"`
	Stale         bool                `json:"stale"`
	ComparableN   int                 `json:"comparable_count"`
	MedianCents   *int64              `json:"median_cents"`
	BelowMedianPC int                 `json:"below_median_percent"`
	Scam          scam.ScamCheck      `json:"scam"`
	// Bid is set for a bid listing ("Bieden vanaf € X", or "Bieden"), which a
	// product's deals show apart from the buy-now ones: never saved, alerted
	// or compared, as its amount is where the bidding starts.
	Bid *BidInfo `json:"bid,omitempty"`

	// The checks behind Scam, loaded for the deals that are shown or alerted.
	ListingCheck *marktplaats.ListingCheck `json:"-"`
	SellerCheck  *marktplaats.SellerCheck  `json:"-"`
	AICheck      *scam.AICheck             `json:"-"`
}

// BidInfo is what a product's deals know about a bid listing.
type BidInfo struct {
	// LowStart: "Bieden" without an amount, or a start that says little about
	// what it will go for: under € 25, or under half the usual fixed price.
	LowStart bool `json:"low_start"`
	// InReach: a clean, fresh listing whose bidding starts at or under the
	// max, or starts low. A product's deals show these with the saved ones.
	InReach bool `json:"in_reach"`
	// FixedMedianCents is the median fixed price of comparable listings, when
	// there are enough of them.
	FixedMedianCents *int64 `json:"fixed_median_cents"`
	// New: first seen in the last 24 hours, so likely just put on. The store
	// fills it in, and Bids and HighestCents when the listing page was read
	// in the last hours (nil: not known).
	New          bool   `json:"new"`
	Bids         *int   `json:"bids"`
	HighestCents *int64 `json:"highest_cents"`
}

var consolePatterns = map[string]string{
	"ps5":         `\b(ps\s*5|play\s*station\s*5)\b`,
	"ps4":         `\b(ps\s*4|play\s*station\s*4)\b`,
	"xbox-series": `\bxbox\s+series\b`,
	"switch":      `\b(nintendo\s+switch|switch\s+(oled|lite|2|console))\b|^switch$`,
}

func ConsoleFamily(text string) string {
	for _, family := range []string{"ps5", "ps4", "xbox-series", "switch"} {
		if marktplaats.HasPattern(text, consolePatterns[family]) {
			return family
		}
	}
	return ""
}

// classifyOptions are the rules classify applies beyond the listing itself.
type classifyOptions struct {
	excludeReserved bool
	// priceCheck is the price checker's reading: it wants as many listings
	// of the product as it can get, to tell the going rate, where an alert
	// wants only a clean offer. It also takes bid listings ("Bieden vanaf",
	// and "Bieden" without an amount), and words in the title that only
	// describe the thing for sale (looseSubject, clearConsoleSubject).
	priceCheck bool
	// bids is a product's deals' reading: bid listings pass on their price,
	// as the price checker's do, but the title rules stay strict.
	bids bool
	// rules are the deal rules: the words, the accessories, the fake price
	// and what listings are compared on. Zero means the defaults.
	rules config.DealRules
}

// isBid says whether p is a bid listing: "Bieden vanaf € X" (MIN_BID) or
// "Bieden" without an amount (FAST_BID).
func isBid(p marktplaats.Product) bool { return p.PriceType == "MIN_BID" || p.PriceType == "FAST_BID" }

// classifyDeal writes the warnings and extras in English; AssessDeals writes
// them again in the reader's language. The comparison group uses the English
// extras, so it doesn't depend on the language.
func classifyDeal(p marktplaats.Product, search marktplaats.SearchConfig, excludeReserved ...bool) DealFacts {
	skipReserved := true
	if len(excludeReserved) > 0 {
		skipReserved = excludeReserved[0]
	}
	return classify(p, search, classifyOptions{excludeReserved: skipReserved})
}

func classify(p marktplaats.Product, search marktplaats.SearchConfig, opts classifyOptions) DealFacts {
	title, body, query := marktplaats.ListingText(p.Title), marktplaats.ListingText(p.Description), marktplaats.ListingText(search.Query)
	bid := (opts.priceCheck || opts.bids) && isBid(p)
	text := title + " " + body
	f := DealFacts{Family: ConsoleFamily(query), Model: "Not specified", Edition: "Not specified", Storage: "Not specified", Condition: "Not specified", Extras: []string{}, Warnings: []string{}, Eligible: true}
	switch {
	case marktplaats.HasPattern(text, `\b(refurbished|gereviseerd)\b`):
		f.Condition = "Refurbished (seller claim)"
	case marktplaats.HasPattern(text, `\b(als nieuw|like new|gebruikt|used|werkend|working|werkt goed|werkt perfect|goede staat)\b`):
		f.Condition = "Used / working (seller claim)"
	case marktplaats.HasPattern(text, `\b(sealed|geseald|ongeopend|ongebruikt|nieuw in doos|new in box|brand new)\b`):
		f.Condition = "New / sealed (seller claim)"
	}
	// A watch explicitly for an accessory is not a complete-console watch.
	if RequestsRelatedProduct(query) {
		f.Family = ""
	}
	warn := func(key string, args ...any) { f.warnings = append(f.warnings, msg{key, args}) }
	mention := func(key string, args ...any) { f.extras = append(f.extras, msg{key, args}) }
	reject := func(key string, args ...any) { f.Eligible = false; warn(key, args...) }
	rules := opts.rules
	if rules.MinComparables == 0 {
		rules = config.DefaultDealRules()
	}
	if m := productMismatch(title, body, query, f.Family, opts.priceCheck, accessoryKinds(rules)); m.reason != "" {
		f.ProductMismatch = true
		f.kind, f.kindWords = m.kind, m.words
		reject(m.reason)
	}
	// "Bieden" without an amount has nothing to compare, but the price
	// checker still lists it, with its bids, and a product's deals flag it.
	// So do they "Bieden vanaf € 0", as Marktplaats sends many bid listings.
	unpriced := bid && (p.PriceType == "FAST_BID" || opts.bids && p.PriceCents != nil && *p.PriceCents == 0)
	if !unpriced && (p.PriceType != "FIXED" && !bid && !countedBid(p, rules) || p.PriceCents == nil || *p.PriceCents <= 0 || *p.PriceCents > 99999999999) {
		reject("deals.warning.no_fixed_price")
	}
	if p.Reserved && opts.excludeReserved {
		reject("deals.warning.reserved")
	}
	if hasWords(title, rules.Wanted) || hasWords(text, rules.WantedText) {
		reject("deals.warning.wanted")
	}
	if hasWords(notDamaged(text), rules.Damage) {
		reject("deals.warning.damage")
	}
	// "Bieden vanaf" is what a bid listing is; a fixed price that says so
	// may be only a starting price.
	if hasWords(text, rules.Rental) || !bid && !countedBid(p, rules) && marktplaats.HasPattern(text, startingPrice) {
		reject("deals.warning.price_kind")
	}
	if marktplaats.HasPattern(text, `\b(account(s)?|digitale bibliotheek|digital library)\b`) && f.Family != "" {
		reject("deals.warning.account")
	}
	if f.Family != "" {
		coreTitle := listingSubject(title, query)
		// A bid listing may start low to draw bids; the price check lists it
		// without counting its amount (AssessPriceCheck), and a product's
		// deals flag it (BidInfo.LowStart).
		if !bid && p.PriceCents != nil && *p.PriceCents <= rules.FakePriceCents {
			reject("deals.warning.placeholder_price", rules.FakePriceCents/100)
		}
		modelText := coreTitle
		// Do not turn a vague title into a specific version from compatibility text.
		switch f.Family {
		case "ps5", "ps4":
			base := strings.ToUpper(f.Family)
			switch {
			// There is no Slim Pro: a title that names both is a Slim, and
			// the "pro" is about something else ("Samsung 990 PRO" SSD).
			case marktplaats.HasPattern(modelText, `\bslim\b`):
				f.Model = base + " Slim"
			case marktplaats.HasPattern(modelText, `\bpro\b`):
				f.Model = base + " Pro"
			case marktplaats.HasPattern(modelText, `\b(original|origineel|originele|fat|phat)\b`):
				f.Model = base + " Original"
			default:
				f.Model = base + " (version unspecified)"
			}
			if marktplaats.HasPattern(modelText, `\b(digital|digitale|digitaal)\b`) {
				f.Edition = "Digital"
			}
			if marktplaats.HasPattern(modelText, `\b(disc|disk|cd|blu.?ray)\b`) {
				f.Edition = "Disc"
			}
			if marktplaats.HasPattern(title, `\b(zonder|without|no)\s+(disc|disk|cd)(\s*drive)?\b`) {
				f.Edition = "Digital"
			}
			if marktplaats.HasPattern(title, `(?:\+|\bmet\b|\bwith\b|\binclusief\b|\bincl\.?)\s+(?:een\s+)?(?:disc|disk)\s*drive\b`) {
				f.Edition = "Disc"
			}
		case "xbox-series":
			if marktplaats.HasPattern(modelText, `\bseries\s+s\b`) {
				f.Model = "Xbox Series S"
			}
			if marktplaats.HasPattern(modelText, `\bseries\s+x\b`) {
				f.Model = "Xbox Series X"
			}
			if marktplaats.HasPattern(modelText, `\b(digital|digitale|digitaal)\b`) {
				f.Edition = "Digital"
			}
			if marktplaats.HasPattern(modelText, `\b(disc|disk)\b`) {
				f.Edition = "Disc"
			}
		case "switch":
			switch {
			case marktplaats.HasPattern(modelText, `\bswitch\s*2\b`):
				f.Model = "Nintendo Switch 2"
			case marktplaats.HasPattern(modelText, `\boled\b`):
				f.Model = "Nintendo Switch OLED"
			case marktplaats.HasPattern(modelText, `\blite\b`):
				f.Model = "Nintendo Switch Lite"
			case marktplaats.HasPattern(modelText, `\b(v1|v2|original|origineel)\b`):
				f.Model = "Nintendo Switch " + marktplaats.CachedRegexp(`\b(v1|v2|original|origineel)\b`).FindString(modelText)
			default:
				f.Model = "Nintendo Switch (version unspecified)"
			}
		}
		// A version named in the watch is a requirement, not a scoring bonus.
		for _, version := range []string{"slim", "pro", "digital", "disc", "oled", "lite"} {
			if marktplaats.HasPattern(query, `\b`+version+`\b`) && !marktplaats.HasPattern(strings.ToLower(f.Model+" "+f.Edition), `\b`+version+`\b`) {
				reject("deals.warning.version_missing", version)
			}
		}
		if marktplaats.HasPattern(query, `\bseries\s+[sx]\b`) && !strings.Contains(strings.ToLower(f.Model), marktplaats.CachedRegexp(`\bseries\s+[sx]\b`).FindString(query)) {
			reject("deals.warning.xbox_missing")
		}
		if marktplaats.HasPattern(query, `\bswitch\s+2\b`) && f.Model != "Nintendo Switch 2" {
			reject("deals.warning.switch2_missing")
		}
		if strings.Contains(f.Model, "unspecified") || f.Model == "Not specified" {
			warn("deals.warning.version_unknown")
		}
		if f.Edition == "Not specified" && f.Family != "switch" {
			warn("deals.warning.edition_unknown")
		}
	} else {
		f.Family = "other"
		f.Model = strings.TrimSpace(search.Query)
		warn("deals.warning.not_console")
	}
	if match := marktplaats.CachedRegexp(`\b(\d+(?:[.,]\d+)?)\s*(tb|gb)\b`).FindStringSubmatch(title); match != nil {
		f.Storage = strings.ReplaceAll(match[1], ",", ".") + " " + strings.ToUpper(match[2])
	}
	extraText := title
	// Only explicit inclusion clauses in the description count as bundle hints.
	if !marktplaats.HasPattern(body, `\b(niet|not|zonder|without|exclusief|excluding)\b`) {
		for _, clause := range marktplaats.CachedRegexp(`\b(met|with|inclusief|incl\.?|including)\b[^.!?]{0,160}`).FindAllString(body, -1) {
			extraText += " " + clause
		}
	}
	for _, extra := range [][2]string{{"controllers", `\b([2-9]|1[0-9])\s*(?:x\s*)?(?:controllers?|dualsense|dualshock)\b`}, {"games", `\b([1-9]|[1-9][0-9])\s*(?:x\s*)?(?:games?|spellen|spelletjes)\b`}} {
		if match := marktplaats.CachedRegexp(extra[1]).FindStringSubmatch(extraText); match != nil && !marktplaats.HasPattern(extraText, `\b(zonder|without|exclusief|excluding)\s+`+match[1]+`\b`) {
			count, _ := strconv.Atoi(match[1])
			mention("deals.extra.count", count, extra[0])
			f.ExtraCount += count
		}
	}
	if marktplaats.HasPattern(extraText, `\b(met|with|inclusief|incl)\b|\+`) {
		for _, extra := range []string{"headset", "dock", "stuur"} {
			if marktplaats.HasPattern(extraText, `\b`+extra+`\b`) {
				mention("deals.extra.item", extra)
				f.ExtraCount++
			}
		}
		if len(f.extras) == 0 && marktplaats.HasPattern(extraText, `\b(games?|spellen|controllers?|dualsense)\b`) {
			mention("deals.extra.bundle")
		}
	}
	if marktplaats.HasPattern(text, `\b(zonder|without|geen|no)\s+controllers?\b`) {
		warn("deals.warning.no_controller")
		mention("deals.extra.no_controller")
	}
	if p.Promoted {
		warn("deals.warning.promoted")
	}
	f.localize(i18n.EN)
	if rules.Compare == "model" {
		f.Comparison = modelComparison(f, p, query)
	} else if f.Family != "other" && !strings.Contains(f.Model, "unspecified") && f.Model != "Not specified" {
		// Only like-for-like, explicitly labelled versions and bundle sizes.
		if f.Edition != "Not specified" || f.Family == "switch" {
			f.Comparison = strings.Join([]string{f.Family, f.Model, f.Edition, f.Storage, f.Condition, strings.Join(f.Extras, ",")}, "|")
		}
	}
	return f
}

// AssessDeals compares the deals and scores their scam risk, with the
// warnings, extras and scam reasons in lang, under cfg's deal rules. Bid
// listings get a BidInfo; the comparisons, the max and the good deals are
// about prices only: fixed ones, and "Bieden vanaf" when the rules count it.
func AssessDeals(deals []Deal, cfg config.Config, now time.Time, lang i18n.Lang) {
	rules := cfg.DealRules()
	groups := map[string][]int{}
	for i := range deals {
		d := &deals[i]
		d.AtTarget, d.GoodDeal, d.MedianCents, d.BelowMedianPC, d.ComparableN, d.Bid = false, false, nil, 0, 0, nil
		d.Facts = classify(d.Product, cfg.Search, classifyOptions{excludeReserved: !cfg.Search.IncludeReserved, bids: true, rules: rules})
		d.Stale = now.Sub(time.UnixMilli(d.LastSeenMS)) > Freshness(rules)
		if isBid(d.Product) && !countedBid(d.Product, rules) {
			d.Bid = &BidInfo{}
		} else if d.Facts.Eligible && d.Facts.Comparison != "" && (rules.CountPromoted || !d.Product.Promoted) && now.Sub(time.UnixMilli(d.LastSeenMS)) <= ComparisonWindow {
			groups[d.Facts.Comparison] = append(groups[d.Facts.Comparison], i)
		}
	}
	positions := map[int]int{}
	for _, indices := range groups {
		sort.Slice(indices, func(i, j int) bool {
			return *deals[indices[i]].Product.PriceCents < *deals[indices[j]].Product.PriceCents
		})
		for pos, index := range indices {
			positions[index] = pos
		}
	}
	for i := range deals {
		d := &deals[i]
		indices := groups[d.Facts.Comparison]
		own, included := positions[i]
		d.ComparableN = len(indices)
		if included {
			d.ComparableN--
		}
		if d.Facts.Eligible && d.ComparableN >= rules.MinComparables && !d.Product.Promoted {
			priceAt := func(index int) int64 {
				if included && index >= own {
					index++
				}
				return *deals[indices[index]].Product.PriceCents
			}
			median := priceAt(d.ComparableN / 2)
			if d.ComparableN%2 == 0 {
				lower := priceAt(d.ComparableN/2 - 1)
				median = lower + (median-lower)/2
			}
			if d.Bid != nil {
				d.Bid.FixedMedianCents = &median
			} else {
				d.MedianCents = &median
				price := *d.Product.PriceCents
				d.BelowMedianPC = int((median - price) * 100 / median)
				if price < median*int64(rules.TooGoodPercent)/100 {
					d.Facts.Eligible = false
					d.Facts.warnings = append(d.Facts.warnings, msg{"deals.warning.far_below", []any{rules.TooGoodPercent}})
				}
				d.GoodDeal = d.Facts.Eligible && !d.Stale && price <= median*int64(100-rules.GoodDealPercent)/100
			}
		}
		d.Facts.localize(lang)
		if d.Bid != nil {
			assessBid(d, cfg, rules)
		} else {
			d.AtTarget = d.Facts.Eligible && !d.Stale && cfg.Notifications.MaxPrice != nil && *d.Product.PriceCents <= int64(*cfg.Notifications.MaxPrice)
		}
		d.Scam = scam.AssessScam(d.Product, d.ListingCheck, d.SellerCheck, d.AICheck, d.MedianCents, lang)
	}
}

// assessBid says whether a bid listing's start is low, and whether it is in
// reach of the max. Its start is never compared with the median as a price
// would be: a low start is what draws the bids.
func assessBid(d *Deal, cfg config.Config, rules config.DealRules) {
	start := d.Product.PriceCents
	floor := rules.FakePriceCents
	if median := d.Bid.FixedMedianCents; median != nil {
		floor = max(floor, *median/2)
	}
	d.Bid.LowStart = d.Product.PriceType == "FAST_BID" || start == nil || *start < floor
	limit := cfg.Notifications.MaxPrice
	d.Bid.InReach = d.Facts.Eligible && !d.Stale && limit != nil && (d.Bid.LowStart || *start <= int64(*limit))
}

func SortDeals(deals []Deal) {
	sort.SliceStable(deals, func(i, j int) bool {
		a, b := deals[i], deals[j]
		// Buy-now first, even a saved deal now held for review: a bid
		// listing's amount is only where bidding starts.
		if (a.Bid == nil) != (b.Bid == nil) {
			return a.Bid == nil
		}
		if a.Facts.Eligible != b.Facts.Eligible {
			return a.Facts.Eligible
		}
		if a.Stale != b.Stale {
			return !a.Stale
		}
		if a.Product.PriceCents == nil || b.Product.PriceCents == nil {
			return a.Product.PriceCents != nil && b.Product.PriceCents == nil
		}
		if *a.Product.PriceCents != *b.Product.PriceCents {
			return *a.Product.PriceCents < *b.Product.PriceCents
		}
		if a.Facts.ExtraCount != b.Facts.ExtraCount {
			return a.Facts.ExtraCount > b.Facts.ExtraCount
		}
		if a.LastSeenMS != b.LastSeenMS {
			return a.LastSeenMS > b.LastSeenMS
		}
		return a.Product.ID < b.Product.ID
	})
}

// AlertMatches says whether p passes the alert rules of c. A "Bieden vanaf"
// the deal rules count as a price passes as a fixed price would.
func AlertMatches(c config.Config, p marktplaats.Product) bool {
	rules := c.DealRules()
	// A product with its own price types (manual) keeps them.
	matched := p
	if c.Search.SmartDeals() && countedBid(p, rules) {
		matched.PriceType = "FIXED"
	}
	if !c.Notifications.Matches(matched) {
		return false
	}
	return !c.Search.SmartDeals() || c.Notifications.MaxPrice != nil && Priced(p, rules) &&
		classify(p, c.Search, classifyOptions{excludeReserved: !c.Search.IncludeReserved, rules: rules}).Eligible
}

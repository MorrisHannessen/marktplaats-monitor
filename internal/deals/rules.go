package deals

import (
	"regexp"
	"strings"
	"sync"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/marktplaats"
)

// The deal rules (config.DealRules) as the classification uses them.

// wordsPattern is one alternation of words, each matched as written, with
// any run of spaces between its parts; "" for no words.
func wordsPattern(words []string) string {
	parts := make([]string, 0, len(words))
	for _, word := range words {
		fields := strings.Fields(word)
		for i, field := range fields {
			fields[i] = regexp.QuoteMeta(field)
		}
		if len(fields) > 0 {
			parts = append(parts, strings.Join(fields, `\s+`))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return `(?:` + strings.Join(parts, "|") + `)`
}

// wholeWords matches words between characters that are no letter or digit, so
// a word that ends in a dot or a plus still stands on its own.
func wholeWords(words []string) string {
	pattern := wordsPattern(words)
	if pattern == "" {
		return ""
	}
	return `(?:^|[^\pL\pN])` + pattern + `(?:$|[^\pL\pN])`
}

// hasWords says whether text holds one of words.
func hasWords(text string, words []string) bool {
	pattern := wholeWords(words)
	return pattern != "" && ruleRegexp(pattern).MatchString(text)
}

// The patterns of an admin's word lists change with every draft the
// Dealregels page tries, so they don't go in marktplaats.CachedRegexp, which
// keeps every pattern forever: this cache starts over when it is full.
var (
	ruleRegexps   = map[string]*regexp.Regexp{}
	ruleRegexpsMu sync.Mutex
)

// Room for the patterns of two sets of rules (the ones that hold and a
// draft): a list each, and every word on its own (WordHits).
const ruleRegexpsMax = 4096

func ruleRegexp(pattern string) *regexp.Regexp {
	ruleRegexpsMu.Lock()
	defer ruleRegexpsMu.Unlock()
	if re, ok := ruleRegexps[pattern]; ok {
		return re
	}
	if len(ruleRegexps) >= ruleRegexpsMax {
		ruleRegexps = map[string]*regexp.Regexp{}
	}
	re := regexp.MustCompile(`(?i)` + pattern)
	ruleRegexps[pattern] = re
	return re
}

// WordHits says which of words text holds, in the order of words.
func WordHits(text string, words []string) []string {
	hits := []string{}
	for _, word := range words {
		if hasWords(text, []string{word}) {
			hits = append(hits, word)
		}
	}
	return hits
}

// startingPrice: words that make a fixed price only where the price starts.
const startingPrice = `\b(vanafprijs|prijs vanaf|bieden vanaf|bieden mag vanaf|bidding from)\b|\bvanaf\s+€?\s*\d`

// wantedHits are the words that make p a wanted ad, per list: the wanted
// words in the title, and the wanted phrases anywhere ("ik zoek").
func wantedHits(title, text string, rules config.DealRules) (inTitle, inText []string) {
	return WordHits(title, rules.Wanted), WordHits(text, rules.WantedText)
}

// notDamaged takes out "geen defect", "niet kapot" and the like, so they don't
// read as damage.
func notDamaged(text string) string {
	return marktplaats.CachedRegexp(`\b(geen|niet|no|not)\s+(defect(en)?|kapot|broken|damage(d)?)\b`).ReplaceAllString(text, " ")
}

// Priced says whether p has a price the deals count: a fixed price, or with
// rules.BidFrom a "Bieden vanaf" above the fake price.
func Priced(p marktplaats.Product, rules config.DealRules) bool {
	if p.PriceCents == nil || *p.PriceCents <= 0 {
		return false
	}
	return p.PriceType == "FIXED" || countedBid(p, rules)
}

// countedBid: a "Bieden vanaf € X" the rules count as a price.
func countedBid(p marktplaats.Product, rules config.DealRules) bool {
	return rules.BidFrom && p.PriceType == "MIN_BID" && p.PriceCents != nil && *p.PriceCents > rules.FakePriceCents
}

// Freshness is how long ago a listing may have been seen to count as for sale.
func Freshness(rules config.DealRules) time.Duration {
	return time.Duration(rules.FreshMinutes) * time.Minute
}

// marketCondition is the condition the "model" comparison groups on:
// Marktplaats's own label when the seller chose one, else the seller's
// words. A listing labelled as not working is in no group.
func marketCondition(p marktplaats.Product, claim string) string {
	for _, a := range p.Attributes {
		if a.Key != "condition" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(a.Value)) {
		case "nieuw":
			return "new"
		case "zo goed als nieuw", "gebruikt":
			return "used"
		case "refurbished":
			return "refurbished"
		case "niet werkend":
			return ""
		}
	}
	switch {
	case strings.HasPrefix(claim, "New"):
		return "new"
	case strings.HasPrefix(claim, "Refurbished"):
		return "refurbished"
	}
	return "used"
}

// modelComparison is the "model" comparison: the model and the condition
// only. Slim, original and an unnamed version of a PlayStation are one, a
// Pro is apart; an unnamed edition counts as a disc one. A product that is no
// console is one group per condition. "" for a listing in no group.
func modelComparison(f DealFacts, p marktplaats.Product, query string) string {
	condition := marketCondition(p, f.Condition)
	if condition == "" {
		return ""
	}
	edition := "disc"
	if f.Edition == "Digital" {
		edition = "digital"
	}
	switch f.Family {
	case "ps5", "ps4":
		model := "standard"
		if strings.HasSuffix(f.Model, " Pro") {
			model = "pro"
		}
		return strings.Join([]string{f.Family, model, edition, condition}, "|")
	case "xbox-series":
		if f.Model == "Not specified" {
			return ""
		}
		return strings.Join([]string{f.Family, f.Model, edition, condition}, "|")
	case "switch":
		if strings.Contains(f.Model, "unspecified") {
			return ""
		}
		return strings.Join([]string{f.Family, f.Model, condition}, "|")
	}
	return strings.Join([]string{"other", strings.Join(strings.Fields(query), " "), condition}, "|")
}

package config

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"slices"
	"strings"

	"marktplaats-monitor/internal/i18n"
)

// DealRules are the rules that turn listings into deals, the same for every
// product. An admin changes them on the Dealregels page; until then they are
// DefaultDealRules, which are the rules the app had before the page.
type DealRules struct {
	// BidFrom counts "Bieden vanaf € X" as a price, like a fixed price, when
	// X is above FakePriceCents: in the market, for the max and in alerts.
	BidFrom bool `json:"bid_from"`
	// FakePriceCents: a console at or under this price, and a bid that starts
	// there, is no real price.
	FakePriceCents int64 `json:"fake_price_cents"`
	// Compare is what listings are compared on: "exact" (version, edition,
	// storage, condition and extras, all as the seller words them) or "model"
	// (the model and the condition, from Marktplaats's own labels first).
	Compare string `json:"compare"`
	// MinComparables: a market price needs at least this many other listings.
	MinComparables int `json:"min_comparables"`
	// GoodDealPercent: a good deal is at least this many percent under the market.
	GoodDealPercent int `json:"good_deal_percent"`
	// TooGoodPercent: under this share of the market a price is held for review.
	TooGoodPercent int `json:"too_good_percent"`
	// CountPromoted counts promoted listings (Topadvertenties) in the market.
	CountPromoted bool `json:"count_promoted"`
	// FreshMinutes: a listing seen less than this long ago counts as for sale.
	FreshMinutes int `json:"fresh_minutes"`
	// CheapestRounds: every other search of a product is cheapest first.
	// Off, every search is newest first.
	CheapestRounds bool `json:"cheapest_rounds"`
	// Words that leave a listing out. Wanted: in the title; WantedText:
	// anywhere, the description too. Damage and Rental: anywhere.
	Wanted     []string `json:"wanted"`
	WantedText []string `json:"wanted_text"`
	Damage     []string `json:"damage"`
	Rental     []string `json:"rental"`
	// AccessoriesOff are the kinds of accessory (deals.AccessoryKinds) that
	// no longer leave a listing out; AccessoryWords are extra ones that do.
	AccessoriesOff []string `json:"accessories_off"`
	AccessoryWords []string `json:"accessory_words"`
	// Biedkans: a listing above the max that has been for sale at least
	// ChanceDays; the offer is ChanceOfferPercent under its price, never
	// under ChanceFloorPercent of it.
	ChanceDays         int `json:"chance_days"`
	ChanceOfferPercent int `json:"chance_offer_percent"`
	ChanceFloorPercent int `json:"chance_floor_percent"`
}

// DefaultDealRules are the rules before an admin changes them.
func DefaultDealRules() DealRules {
	return DealRules{
		FakePriceCents: 2500, Compare: "exact", MinComparables: 5, GoodDealPercent: 15, TooGoodPercent: 40,
		FreshMinutes: 30, CheapestRounds: true,
		Wanted:     []string{"gezocht", "gezoch", "wanted", "inkoop", "we buy"},
		WantedText: []string{"ik zoek", "wij zoeken", "ik koop uw", "op zoek naar"},
		Damage: []string{"defect", "defecte", "defecten", "kapot", "kapotte", "broken", "faulty", "untested", "ongetest", "reparatie", "repair",
			"onderdelen", "parts only", "werkt niet", "niet werkend", "gaat niet aan", "start niet", "banned", "gebanned", "geband"},
		Rental:         []string{"per maand", "per month", "maandbedrag", "huur", "huren", "rental", "aanbetaling", "deposit"},
		AccessoriesOff: []string{}, AccessoryWords: []string{},
		ChanceDays: 14, ChanceOfferPercent: 12, ChanceFloorPercent: 70,
	}
}

// The limits of a word list and a word.
const (
	maxRuleWords   = 100
	maxRuleWordLen = 60
)

var ruleWordPattern = regexp.MustCompile(`^[\pL\pN][\pL\pN '’&.+-]*$`)
var ruleKeyPattern = regexp.MustCompile(`^[a-z_]{1,40}$`)

// DecodeDealRules reads rules sent by the admin page or stored before: what
// they leave out is the default, and the word lists are tidied (Normalize).
func DecodeDealRules(b []byte) (DealRules, error) {
	r := DefaultDealRules()
	if len(b) > 65536 {
		return r, i18n.E("rules.invalid")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&r); err != nil {
		return DefaultDealRules(), i18n.E("rules.invalid")
	}
	if d.Decode(new(any)) != io.EOF {
		return DefaultDealRules(), i18n.E("rules.invalid")
	}
	r.Normalize()
	return r, r.Validate()
}

// Normalize writes every word in lower case, without spaces around it or
// twice, and never leaves a list nil.
func (r *DealRules) Normalize() {
	tidy := func(words []string) []string {
		out := []string{}
		for _, word := range words {
			word = strings.ToLower(strings.Join(strings.Fields(word), " "))
			if word != "" && !slices.Contains(out, word) {
				out = append(out, word)
			}
		}
		return out
	}
	r.Wanted, r.WantedText, r.Damage, r.Rental, r.AccessoryWords = tidy(r.Wanted), tidy(r.WantedText), tidy(r.Damage), tidy(r.Rental), tidy(r.AccessoryWords)
	r.AccessoriesOff = tidy(r.AccessoriesOff)
}

// Validate keeps every rule in a range where the deals still mean something.
func (r DealRules) Validate() error {
	switch {
	case r.Compare != "exact" && r.Compare != "model":
		return i18n.E("rules.compare")
	case r.FakePriceCents < 0 || r.FakePriceCents > 100000 || r.FakePriceCents%100 != 0:
		return i18n.E("rules.fake_price")
	case r.MinComparables < 2 || r.MinComparables > 50:
		return i18n.E("rules.min_comparables")
	case r.GoodDealPercent < 1 || r.GoodDealPercent > 60:
		return i18n.E("rules.good_deal")
	case r.TooGoodPercent < 0 || r.TooGoodPercent >= 100-r.GoodDealPercent:
		return i18n.E("rules.too_good")
	case r.FreshMinutes < 5 || r.FreshMinutes > 24*60:
		return i18n.E("rules.fresh")
	case r.ChanceDays < 1 || r.ChanceDays > 90:
		return i18n.E("rules.chance_days")
	case r.ChanceOfferPercent < 1 || r.ChanceOfferPercent > 50 || r.ChanceFloorPercent < 30 || r.ChanceFloorPercent > 100-r.ChanceOfferPercent:
		return i18n.E("rules.chance_offer")
	}
	for _, list := range [][]string{r.Wanted, r.WantedText, r.Damage, r.Rental, r.AccessoryWords} {
		if len(list) > maxRuleWords {
			return i18n.E("rules.too_many_words", maxRuleWords)
		}
		for _, word := range list {
			if len([]rune(word)) > maxRuleWordLen || !ruleWordPattern.MatchString(word) {
				return i18n.E("rules.word", word)
			}
		}
	}
	for _, key := range r.AccessoriesOff {
		if !ruleKeyPattern.MatchString(key) {
			return i18n.E("rules.invalid")
		}
	}
	return nil
}

// DealRules are the rules a product's deals follow: the ones the store put
// in c.Rules, or the defaults when it didn't (a Config built in a test, or
// sent by a browser).
func (c Config) DealRules() DealRules {
	if c.Rules.MinComparables == 0 {
		return DefaultDealRules()
	}
	return c.Rules
}

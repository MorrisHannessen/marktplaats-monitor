package scam

import (
	"fmt"
	"strings"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
)

// Scam signals are warnings only. They never hide a listing, change deal
// eligibility or cancel an alert; the buyer decides. Rule weights follow common
// Marktplaats fraud patterns: moving payment or contact off the platform,
// unverified or brand-new accounts, sellers abroad or in a far corner of the
// country, reused photos and implausible prices. When the AI check has judged a
// listing, its probability replaces the rule score as the shown scam risk.
const (
	scamPossibleScore = 25
	scamLikelyScore   = 50
	aiPossiblePercent = 30
	aiLikelyPercent   = 60
	// Shipping-only, single-photo, distance and new-account signals apply to
	// items worth posting, not to every cheap game or cable.
	scamValuableCents = 15000
	// Far corners of the country, measured from its centre (see kmFromNLCentre),
	// or far from the buyer's postcode.
	scamFarCornerKM = 145
	scamFarBuyerKM  = 100
)

type ScamSeller struct {
	Name        string   `json:"name"`
	Checked     bool     `json:"checked"`
	Business    bool     `json:"business"`
	ActiveYears *int     `json:"active_years"`
	Reviews     *int     `json:"reviews"`
	Rating      float64  `json:"rating"`
	Verified    []string `json:"verified"`
}

type ScamCheck struct {
	Level   string     `json:"level"`   // none, possible or likely
	Percent int        `json:"percent"` // shown scam risk, 0-100
	Source  string     `json:"source"`  // ai or rules
	Score   int        `json:"score"`   // rule points
	Rules   []string   `json:"rules"`   // the keys of the rules that fired, in the order of Reasons
	Reasons []string   `json:"reasons"` // what they mean, in the reader's language
	Seller  ScamSeller `json:"seller"`
	AI      *AICheck   `json:"ai"`
	// Other sellers' listings that used the same photo.
	PhotoMatches []marktplaats.PhotoMatch `json:"photo_matches,omitempty"`
	// Flags are the rule signals in a few plain words for alerts; Where are
	// the ones about the seller's location.
	Flags []string `json:"flags"`
	Where []string `json:"where"`
}

// Foreign country codes common in Marktplaats fraud reports. Belgian and German
// numbers are left out because border-area sellers use them legitimately.
const foreignPhone = `(\+|\b00)\s?(44|48|234|233|225|237|229|380|40|359|90|91|92|1)[\s\d-]{8,}`

// AssessScam scores p with the rules, which fire by key (payment_outside,
// bank_number, ...), and writes what they mean in lang: Reasons, Flags and
// Where. The result isn't stored, so each reader gets their own language; the
// score and the keys don't depend on it. The AI check gets the keys only, not
// the reasons, which quote what sellers wrote (#114).
func AssessScam(p marktplaats.Product, listing *marktplaats.ListingCheck, seller *marktplaats.SellerCheck, ai *AICheck, median *int64, lang i18n.Lang) ScamCheck {
	out := ScamCheck{Level: "none", Source: "rules", Rules: []string{}, Reasons: []string{}, Flags: []string{}, Where: []string{}, Seller: ScamSeller{Name: p.Seller.Name, Business: p.Seller.Business, Verified: []string{}}}
	t := func(key string, args ...any) string { return i18n.T(lang, key, args...) }
	// fire counts a rule: its points, its reason with args, and its short flag
	// for alerts if it has one (scam.reason.<key>, scam.flag.<key>).
	fire := func(points int, key string, args ...any) {
		out.Score += points
		out.Rules = append(out.Rules, key)
		out.Reasons = append(out.Reasons, t("scam.reason."+key, args...))
		if i18n.Has("scam.flag." + key) {
			out.Flags = append(out.Flags, t("scam.flag."+key))
		}
	}
	// where adds the words for where the seller is (scam.where.<key>).
	where := func(key string, args ...any) { out.Where = append(out.Where, t("scam.where."+key, args...)) }
	description := p.Description
	if listing != nil {
		if listing.Description != "" {
			description = listing.Description
		}
		out.Seller.ActiveYears = listing.ActiveYears
		out.Seller.Business = out.Seller.Business || listing.Business
	}
	text := marktplaats.ListingText(p.Title + " " + description)
	business := out.Seller.Business
	valuable := p.PriceCents != nil && *p.PriceCents >= scamValuableCents
	shippingOnly := strings.EqualFold(strings.TrimSpace(p.Delivery), "Verzenden")

	// Contact and payment outside Marktplaats is the core of most scams.
	if marktplaats.HasPattern(text, `\b(tikkie|betaalverzoek|betaallink|payment link|western union|moneygram|bitcoin|paypal\s+(vrienden|friends))\b`) {
		fire(30, "payment_outside")
	} else if marktplaats.HasPattern(text, `\b(vooruit\s*betal\w*|vooraf\s*betal\w*|eerst\s+betalen|eerst\s+overmaken)\b`) {
		fire(15, "pay_first")
	}
	if marktplaats.HasPattern(text, `\bnl\s?\d{2}\s?[a-z]{4}(\s?\d){10}\b`) {
		fire(30, "bank_number")
	}
	if marktplaats.HasPattern(text, `\b(ik\s+(zit|woon|werk|ben)\s+(nu\s+)?in\s+het\s+buitenland|i\s+am\s+abroad|alleen\s+via\s+(een\s+)?koerier|via\s+(een\s+)?koeriersdienst|courier)\b`) {
		fire(35, "abroad")
	}
	switch {
	case marktplaats.HasPattern(text, foreignPhone):
		fire(40, "foreign_phone")
	case !business && marktplaats.HasPattern(text, `\b(whats\s?app|wa\.me|app\s+me|stuur\s+(een\s+)?app(je)?)\b`):
		fire(15, "whatsapp")
	case !business && marktplaats.HasPattern(text, `(\+31|0031|\b06)[\s-]?\d{2}[\s-]?\d{2}[\s-]?\d{2}[\s-]?\d{2}\b`):
		fire(10, "phone")
	}
	if !business && marktplaats.HasPattern(text, `[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}`) {
		fire(20, "email")
	}
	if !business && marktplaats.HasPattern(text, `(https?://|\bwww\.)`) && !marktplaats.HasPattern(text, `(https?://)?(www\.)?marktplaats\.nl`) {
		fire(20, "link")
	}
	if marktplaats.HasPattern(text, `\b(moet\s+(vandaag|snel)\s+weg|eerste\s+die\s+betaalt|wie\s+het\s+eerst\s+betaalt|vandaag\s+nog\s+betalen|snel\s+beslissen)\b`) {
		fire(10, "pressure")
	}

	if p.Abroad {
		fire(30, "outside_nl")
		where("outside_nl")
	}
	if !business && (p.CountryLevel || listing != nil && listing.CountryLevel) {
		fire(15, "location_hidden")
		where("location_hidden")
	}
	if valuable && !business && !p.Abroad {
		far := false
		if p.DistanceMeters != nil && *p.DistanceMeters >= scamFarBuyerKM*1000 {
			far = true
			fire(10, "far_buyer", *p.DistanceMeters/1000)
			where("far_buyer", *p.DistanceMeters/1000)
		} else if km := kmFromNLCentre(p.Latitude, p.Longitude); km != nil && *km >= scamFarCornerKM {
			far = true
			fire(10, "far_corner", p.City)
			where("far_corner")
		}
		if far && shippingOnly {
			fire(10, "far_shipping")
		}
	}
	if listing != nil && len(listing.PhotoMatches) > 0 {
		sellers := map[string]bool{}
		for _, m := range listing.PhotoMatches {
			sellers[fmt.Sprint(m.SellerID, m.SellerName)] = true
		}
		first := listing.PhotoMatches[0]
		other := t("scam.photo.other_seller")
		if len(sellers) > 1 {
			other = t("scam.photo.other_sellers", len(sellers))
		}
		fire(45, "same_photo", other, first.Title, first.SellerName)
		out.PhotoMatches = listing.PhotoMatches
	}
	if median != nil && p.PriceCents != nil && *median > 0 {
		// English keeps "EUR 650.00", which the AI check reads.
		amount := marktplaats.Money(*median).String()
		if lang == i18n.NL {
			amount = i18n.Euro(lang, *median)
		}
		switch price := *p.PriceCents; {
		case price < *median*40/100:
			fire(40, "price_below_40", amount)
		case price < *median*60/100:
			fire(20, "price_below_60", amount)
		}
	}
	if shippingOnly && valuable && !business {
		fire(10, "shipping_only")
	}
	if listing != nil && listing.Images == 1 && valuable && !business {
		fire(10, "one_photo")
	}

	if listing != nil && listing.ActiveYears != nil && *listing.ActiveYears == 0 && !business {
		fire(20, "new_account")
		if valuable && shippingOnly {
			fire(15, "new_account_ship")
		}
	}
	if seller != nil {
		out.Seller.Checked = true
		reviews := seller.Reviews
		out.Seller.Reviews, out.Seller.Rating = &reviews, seller.Rating
		if seller.BankVerified {
			out.Seller.Verified = append(out.Seller.Verified, "bank")
		}
		if seller.PhoneVerified {
			out.Seller.Verified = append(out.Seller.Verified, "phone")
		}
		if seller.IDVerified {
			out.Seller.Verified = append(out.Seller.Verified, "ID")
		}
		switch {
		case len(out.Seller.Verified) == 0:
			fire(25, "not_verified")
		case !seller.BankVerified:
			fire(10, "bank_unverified")
		}
		if seller.Reviews == 0 && !business {
			fire(15, "no_reviews")
		}
	}
	if business {
		out.Score = max(0, out.Score-15)
	}
	out.Percent = min(out.Score, 95)
	switch {
	case out.Score >= scamLikelyScore:
		out.Level = "likely"
	case out.Score >= scamPossibleScore:
		out.Level = "possible"
	}
	if ai != nil {
		out.AI, out.Source, out.Percent, out.Level = ai, "ai", ai.Percent, "none"
		switch {
		case ai.Percent >= aiLikelyPercent:
			out.Level = "likely"
		case ai.Percent >= aiPossiblePercent:
			out.Level = "possible"
		}
	}
	return out
}

func SamePrice(a, b *int64) bool { return a != nil && b != nil && *a == *b }

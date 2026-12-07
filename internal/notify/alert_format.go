package notify

import (
	"fmt"
	"html"
	"strings"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/scam"
)

// AlertHTML builds a Telegram alert in Telegram's HTML parse mode, in lang and
// in reading order: the product, its price against similar ads, the scam risk,
// where the seller is, and the warning signs in a few plain words. The AI's
// longer reasons fold into an expandable quote; they stay English, only their
// headings are in lang. Every listing or AI value is escaped.
func AlertHTML(lang i18n.Lang, query, label string, p marktplaats.Product, median *int64, facts []string, scam scam.ScamCheck) string {
	return AlertBodyHTML(lang, query, label, p, median, facts, scam) + fmt.Sprintf("<a href=\"%s\">%s</a>", esc(p.URL), esc(i18n.T(lang, "alert.open")))
}

// AlertBodyHTML is AlertHTML without the link to the listing at the end, for
// an alert whose buttons have it (#79).
func AlertBodyHTML(lang i18n.Lang, query, label string, p marktplaats.Product, median *int64, facts []string, scam scam.ScamCheck) string {
	if scam.AI != nil {
		// Cleaned where it comes from already; once more, so no check can
		// put a link in the bot's message (#114).
		ai := cleanCheck(*scam.AI)
		scam.AI = &ai
	}
	icon := map[string]string{"likely": "🔴", "possible": "🟠"}[scam.Level]
	level := "alert.level." + scam.Level
	if icon == "" {
		icon, level = "🟢", "alert.level.none"
	}
	source := i18n.T(lang, "alert.source.ai")
	if scam.AI == nil {
		source = i18n.T(lang, "alert.source.rules")
	}
	var b strings.Builder
	// The seller's title loses links and contact details too: Telegram would
	// make them clickable, in the bot's message (#114).
	b.WriteString("<b>" + esc(cleanText(p.Title, 200)) + "</b>\n" + priceHTML(lang, p))
	// Only a price the deal rules count has a median: a fixed one, or a counted "Bieden vanaf".
	if median != nil && (p.PriceType == "FIXED" || p.PriceType == "MIN_BID") {
		b.WriteString(" · " + esc(i18n.T(lang, "alert.price.similar", i18n.Euro(lang, *median))))
	}
	fmt.Fprintf(&b, "\n%s <b>%s · %d%%</b> · <i>%s</i>\n", icon, esc(i18n.T(lang, level)), scam.Percent, esc(source))
	if where := append([]string{cleanText(p.City, 80)}, scam.Where...); where[0] != "" || len(where) > 1 {
		b.WriteString("📍 " + esc(strings.Trim(strings.Join(where, " · "), " ·")) + "\n")
	}
	flags := scam.Flags
	if len(flags) > 6 {
		flags = flags[:6]
	}
	b.WriteString(bullets(flags))
	if scam.AI != nil && scam.AI.Summary != "" {
		// A quote: the AI's words, not the bot's (#114).
		b.WriteString("<blockquote>🤖 " + esc(scam.AI.Summary) + "</blockquote>\n")
	}

	heading := func(key string) string { return "<b>" + esc(i18n.T(lang, key)) + "</b>\n" }
	var details []string
	if scam.AI != nil {
		if len(scam.AI.Reasons) > 0 {
			details = append(details, heading("alert.heading.ai")+bullets(scam.AI.Reasons))
		}
		odd := scam.AI.OddDetails
		if scam.AI.AIWritten {
			odd = append([]string{i18n.T(lang, "alert.ai_written")}, odd...)
		}
		if len(odd) > 0 {
			details = append(details, heading("alert.heading.odd")+bullets(odd))
		}
	}
	if seller := sellerLine(lang, scam.Seller); seller != "" {
		details = append(details, heading("alert.heading.seller")+esc(seller)+"\n")
	} else if !scam.Seller.Checked {
		details = append(details, heading("alert.heading.seller")+esc(i18n.T(lang, "alert.seller.unknown"))+"\n")
	}
	if len(details) > 0 {
		b.WriteString("<blockquote expandable>" + strings.TrimSuffix(strings.Join(details, "\n"), "\n") + "</blockquote>\n")
	}
	if scam.Level != "none" {
		b.WriteString("⚠️ " + esc(i18n.T(lang, "alert.warning")) + "\n")
	}
	fmt.Fprintf(&b, "\n<i>%s · %s</i>\n", esc(label), esc(query))
	for _, f := range facts {
		b.WriteString(esc(f) + "\n")
	}
	return b.String()
}

func esc(s string) string { return html.EscapeString(s) }

// cleanText takes links and contact details out of what a seller wrote
// (#114); AlertBodyHTML's scam parameter hides the package.
var (
	cleanText  = scam.CleanAIText
	cleanCheck = scam.CleanAICheck
)

func bullets(items []string) string {
	var b strings.Builder
	for _, item := range items {
		if item = strings.TrimSpace(item); item != "" {
			b.WriteString("• " + esc(item) + "\n")
		}
	}
	return b.String()
}

func priceHTML(lang i18n.Lang, p marktplaats.Product) string {
	if p.PriceCents == nil {
		return esc(p.PriceLabel())
	}
	// The amount is a formatted number, so only the text around it is escaped.
	amount := "<b>" + i18n.Euro(lang, *p.PriceCents) + "</b>"
	price := func(key string) string {
		before, after, _ := strings.Cut(i18n.T(lang, key), "%s")
		return esc(before) + amount + esc(after)
	}
	switch p.PriceType {
	case "FIXED":
		return "💶 " + price("alert.price.asking")
	case "MIN_BID":
		return "💶 " + price("alert.price.bids_from")
	}
	return esc(p.PriceLabel())
}

// sellerLine matches the seller summary on the deal list.
func sellerLine(lang i18n.Lang, s scam.ScamSeller) string {
	t := func(key string, args ...any) string { return i18n.T(lang, key, args...) }
	parts := []string{}
	if s.Name != "" {
		// A seller names themselves; Telegram would make a link in it clickable.
		parts = append(parts, cleanText(s.Name, 80))
	}
	if s.Business {
		parts = append(parts, t("alert.seller.business"))
	}
	if s.ActiveYears != nil {
		if y := *s.ActiveYears; y == 0 {
			parts = append(parts, t("alert.seller.new"))
		} else {
			parts = append(parts, i18n.N(lang, "alert.seller.years", y, y))
		}
	}
	if s.Reviews != nil {
		if r := *s.Reviews; r == 0 {
			parts = append(parts, t("alert.seller.no_reviews"))
		} else {
			parts = append(parts, i18n.N(lang, "alert.seller.reviews", r, r, i18n.Decimal(lang, s.Rating, 1)))
		}
	}
	if s.Checked {
		if len(s.Verified) > 0 {
			verified := make([]string, len(s.Verified))
			for i, v := range s.Verified {
				verified[i] = v
				if i18n.Has("alert.verified." + v) {
					verified[i] = t("alert.verified." + v)
				}
			}
			parts = append(parts, t("alert.seller.verified", strings.Join(verified, ", ")))
		} else {
			parts = append(parts, t("alert.seller.not_verified"))
		}
	}
	if len(parts) <= 1 && !s.Checked && s.ActiveYears == nil {
		return ""
	}
	return strings.Join(parts, " · ")
}

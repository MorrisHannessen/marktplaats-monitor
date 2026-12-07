package monitor

import (
	"html"
	"net/url"
	"strings"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/scam"
	"marktplaats-monitor/internal/store"
)

// botLanguage is the language for a chat without an account: the one its user
// set in Telegram, for the languages the app has.
func botLanguage(telegramCode string) i18n.Lang {
	if strings.HasPrefix(strings.ToLower(telegramCode), "en") {
		return i18n.EN
	}
	return i18n.Default
}

// botProducts names at most a few products: an admin can have many.
func botProducts(lang i18n.Lang, products []store.AlertProduct) string {
	names := []string{}
	for i, p := range products {
		if i == telegramListedProducts {
			names = append(names, i18n.T(lang, "telegram.bot.more", len(products)-i))
			break
		}
		name := p.Query
		if p.MaxCents != nil {
			name = i18n.T(lang, "telegram.bot.product_max", p.Query, i18n.Euro(lang, *p.MaxCents))
		}
		names = append(names, name)
	}
	return strings.Join(names, ", ")
}

// botLinked is the answer to a Start that linked. For an account with the AI
// buyer, /stop pauses it and /ontkoppel unlinks (#79).
func botLinked(linked store.LinkedChat, buyerChat bool) string {
	lang := linked.Language
	text := i18n.T(lang, "telegram.bot.linked", linked.Email)
	if len(linked.Products) > 0 {
		text += "\n\n" + i18n.T(lang, "telegram.bot.alerts_on", botProducts(lang, linked.Products))
	}
	return text + "\n" + stopHint(lang, buyerChat)
}

func stopHint(lang i18n.Lang, buyerChat bool) string {
	if buyerChat {
		return i18n.T(lang, "buyer.tg.stop_hint")
	}
	return i18n.T(lang, "telegram.bot.stop_hint")
}

// botSample is an example alert for the first product with a max, a little
// under it, in the alerts' own format. It says it is an example, and its link
// searches Marktplaats for the product.
func botSample(linked store.LinkedChat) string {
	lang := linked.Language
	for _, p := range linked.Products {
		if p.MaxCents == nil || *p.MaxCents < 100 {
			continue
		}
		price := *p.MaxCents * 93 / 100 / 100 * 100
		if price == 0 {
			price = *p.MaxCents
		}
		product := marktplaats.Product{Title: p.Query, PriceCents: &price, PriceType: "FIXED",
			URL: "https://www.marktplaats.nl/q/" + url.QueryEscape(p.Query) + "/"}
		alert := notify.AlertHTML(lang, p.Query, i18n.T(lang, "telegram.bot.sample_label"), product, nil, nil, scam.ScamCheck{Level: "none"})
		return "<i>" + html.EscapeString(i18n.T(lang, "telegram.bot.sample")) + "</i>\n\n" + alert
	}
	return ""
}

func botCodeInvalid(lang i18n.Lang, site string) string {
	text := i18n.T(lang, "telegram.bot.code_old")
	if site == "" {
		return text
	}
	return text + "\n" + site
}

// botHelp is the answer to anything the bot doesn't know. For an account with
// the AI buyer, /stop pauses it and /ontkoppel unlinks (#79).
func botHelp(lang i18n.Lang, site string, buyerChat bool) string {
	text := i18n.T(lang, "telegram.bot.help")
	if site != "" {
		text = i18n.T(lang, "telegram.bot.help_site", site)
	}
	return text + "\n" + stopHint(lang, buyerChat)
}

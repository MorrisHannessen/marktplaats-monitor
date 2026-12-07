package mail

import (
	"strings"

	"marktplaats-monitor/internal/i18n"
)

// The alert email (#33): new deals for the products an account follows, for
// an account that turned email alerts on. One email carries up to ten.
const KindAlert Kind = "alert"

// AccountPage is where email alerts are turned off.
const AccountPage = "/account"

func init() {
	englishPages[AccountPage] = "/en/account"
}

// AlertItem is one deal in an alert email, already in the account's words.
type AlertItem struct {
	// Query is the product it was found for; Reason why it is in the email.
	Query, Reason string
	Title, URL    string
	// Price, then the price of similar listings and the scam risk, or "".
	Price, Compared, Risk, Where string
}

// AlertDigest is the alert email for items. site is APP_URL, for the link to
// turn the email off; "" leaves it out.
func AlertDigest(lang i18n.Lang, items []AlertItem, site string) Message {
	t := func(key string, args ...any) string { return i18n.T(lang, key, args...) }
	subject := t("mail.alert.many", len(items))
	if len(items) == 1 {
		subject = t("mail.alert.single", items[0].Title, items[0].Price)
	} else if sameQuery(items) {
		subject = t("mail.alert.many_for", len(items), items[0].Query)
	}
	blocks := []block{{Text: t("mail.hello")}, {Text: t("mail.alert.lead")}}
	for _, item := range items {
		lines := []string{item.Reason + ": " + item.Title, joinSome(item.Price, item.Compared), joinSome(item.Risk, item.Where)}
		blocks = append(blocks,
			block{Text: strings.Join(nonEmpty(lines), "\n"), Lines: true},
			block{Text: t("mail.alert.open"), URL: item.URL, OwnLine: true})
	}
	blocks = append(blocks, block{Text: t("mail.alert.caveat")})
	if site != "" {
		blocks = append(blocks, block{Text: t("mail.alert.why"), URL: site + PageIn(lang, AccountPage), OwnLine: true})
	} else {
		blocks = append(blocks, block{Text: t("mail.alert.why_no_link")})
	}
	return compose(lang, subject, blocks)
}

func sameQuery(items []AlertItem) bool {
	for _, item := range items[1:] {
		if item.Query != items[0].Query {
			return false
		}
	}
	return true
}

func joinSome(parts ...string) string { return strings.Join(nonEmpty(parts), " · ") }

func nonEmpty(parts []string) []string {
	out := parts[:0:0]
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			out = append(out, p)
		}
	}
	return out
}

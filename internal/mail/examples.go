package mail

import (
	"time"

	"marktplaats-monitor/internal/i18n"
)

// Example is one email the app sends, written with made-up values: the
// copies under Templates in Resend (cmd/mail-templates) come from these.
// Name is what the email is, Lang its language.
type Example struct {
	Name string
	Lang i18n.Lang
	Message
}

// Examples is every email the app sends, in both languages, with the
// variants that change the text the most. The contact form's email only
// comes in Dutch: we read it ourselves.
func Examples() []Example {
	const site = "https://marktplaats-monitor.com"
	when := time.Date(2026, time.November, 16, 21, 40, 0, 0, amsterdam)
	var out []Example
	for _, lang := range []i18n.Lang{i18n.NL, i18n.EN} {
		address := "jij@voorbeeld.nl"
		if lang == i18n.EN {
			address = "you@example.com"
		}
		add := func(name string, m Message) { out = append(out, Example{Name: name, Lang: lang, Message: m}) }
		add("signup_code", SignupCode(lang, "482913", TokenLink(site, lang, ConfirmAccountPage, "voorbeeld")))
		add("reauth_code", ReauthCode(lang, "482913"))
		add("account_exists", AccountExists(lang, site, when, false, false))
		add("password_reset", PasswordReset(lang, address, ResetLink(site, lang, "voorbeeld")))
		add("password_changed", PasswordChanged(lang, address, site, when, false, false))
		add("email_change", EmailChange(lang, TokenLink(site, lang, ConfirmEmailPage, "voorbeeld")))
		add("email_changed", EmailChanged(lang, "nieuw@voorbeeld.nl", TokenLink(site, lang, UndoEmailPage, "voorbeeld"), when))
		add("account_deleted", AccountDeleted(lang, site, when))
		add("account_deleted_by_admin", AccountDeletedByAdmin(lang, site, when, true))
		add("account_restored", AccountRestored(lang, site))
		add("code_sign_up_agent", CodeSignIn(lang, "482913", false, false, "Claude Code"))
		add("code_sign_in_web", CodeSignIn(lang, "482913", true, true, ""))
		add("alert", AlertDigest(lang, []AlertItem{
			{Query: "PS5 Slim", Reason: "≤ €300", Title: "PS5 Slim + 2 controllers", URL: "https://www.marktplaats.nl/v/games/m2000000001", Price: "€255", Compared: "~€290", Risk: "8%", Where: "Houten"},
			{Query: "PS5 Slim", Reason: "≤ €300", Title: "PS5 Slim digital", URL: "https://www.marktplaats.nl/v/games/m2000000002", Price: "€210", Compared: "~€290", Risk: "74%", Where: "Amersfoort"},
		}, site))
	}
	out = append(out, Example{Name: "contact", Lang: i18n.NL, Message: Contact("bezoeker@voorbeeld.nl", i18n.EN, "Hoi,\nWerkt de monitor ook voor Marktplaats België?")})
	return out
}

package mail

import (
	"strconv"
	"time"
	// The container has no time zone files; the "password changed" email
	// says when, in Dutch time.
	_ "time/tzdata"

	"marktplaats-monitor/internal/i18n"
)

// The pages the emails link to, by their Dutch path. Links are always built
// from the site's address (APP_URL), never from a request's Host header, so a
// forged Host can't make a reset email point somewhere else.
const (
	NewPasswordPage    = "/nieuw-wachtwoord"
	ForgotPasswordPage = "/wachtwoord-vergeten"
	ContactPage        = "/contact"
)

// englishPages is the English address of each page above. The same as in
// internal/web/pages.go and frontend/src/router.ts; a test in internal/web
// checks that they agree.
var englishPages = map[string]string{
	NewPasswordPage:    "/en/new-password",
	ForgotPasswordPage: "/en/forgot-password",
	ContactPage:        "/en/contact",
}

// Pages returns the pages the emails link to, Dutch path first. For tests.
func Pages() map[string]string { return englishPages }

// PageIn is the address of a Dutch page in lang.
func PageIn(lang i18n.Lang, dutch string) string {
	if lang == i18n.EN {
		return englishPages[dutch]
	}
	return dutch
}

// ResetLink is the link in a reset email. The token sits after #, so the
// browser never sends it to the server: it stays out of access logs and the
// Referer header, and opening the page doesn't use it.
func ResetLink(site string, lang i18n.Lang, token string) string {
	return site + PageIn(lang, NewPasswordPage) + "#t=" + token
}

// PasswordReset is the email with a reset link (#16, email G).
func PasswordReset(lang i18n.Lang, address, link string) Message {
	t := func(key string, args ...any) string { return i18n.T(lang, key, args...) }
	return compose(lang, t("mail.reset.subject"), []block{
		{Text: t("mail.hello")},
		{Text: t("mail.reset.asked", address)},
		{Text: t("mail.reset.button"), URL: link, Button: true},
		{Text: t("mail.reset.works")},
		{Text: t("mail.reset.not_you")},
	})
}

// PasswordChanged is the email after every password change (#16, email H).
// The form doesn't reset an admin's password, so an admin is told to use the
// server instead. keptHere is a change on the account page, where this
// browser stays signed in and only the others are signed out (#17).
func PasswordChanged(lang i18n.Lang, address, site string, when time.Time, admin, keptHere bool) Message {
	t := func(key string, args ...any) string { return i18n.T(lang, key, args...) }
	day, clock := dutchTime(lang, when)
	signedOut := t("mail.changed.when", address, day, clock)
	if keptHere {
		signedOut = t("mail.changed.when_others", address, day, clock)
	}
	blocks := []block{
		{Text: t("mail.hello")},
		{Text: signedOut},
	}
	if admin {
		blocks = append(blocks, block{Text: t("mail.changed.not_you_adm")})
	} else {
		blocks = append(blocks,
			block{Text: t("mail.changed.not_you"), URL: site + PageIn(lang, ForgotPasswordPage), OwnLine: true},
			block{Text: t("mail.changed.tell_us"), URL: site + PageIn(lang, ContactPage), After: "."})
	}
	return compose(lang, t("mail.changed.subject"), blocks)
}

var amsterdam = func() *time.Location {
	location, err := time.LoadLocation("Europe/Amsterdam")
	if err != nil {
		panic(err) // time/tzdata is embedded
	}
	return location
}()

var dutchMonths = [...]string{"januari", "februari", "maart", "april", "mei", "juni", "juli", "augustus", "september", "oktober", "november", "december"}

// dutchTime writes when in Dutch time as a day ("2 november" or "2 November")
// and a clock time ("21:40").
func dutchTime(lang i18n.Lang, when time.Time) (day, clock string) {
	when = when.In(amsterdam)
	month := when.Month().String()
	if lang == i18n.NL {
		month = dutchMonths[when.Month()-1]
	}
	return strconv.Itoa(when.Day()) + " " + month, when.Format("15:04")
}

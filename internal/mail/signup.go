package mail

import (
	"time"

	"marktplaats-monitor/internal/i18n"
)

// The emails of the sign-up (#18): E with the code and the link to a new
// address, F to the owner of an address that already has an account.
const (
	KindSignupCode    Kind = "signup_code"
	KindAccountExists Kind = "account_exists"
	// KindReauthCode proves it's the owner before a key, an app or a first
	// password (#107).
	KindReauthCode Kind = "reauth_code"
)

// ReauthCode is the email with a code that proves it's the account's owner
// (#107), before an AI key, an app or a first password.
func ReauthCode(lang i18n.Lang, code string) Message {
	t := func(key string, args ...any) string { return i18n.T(lang, key, args...) }
	return compose(lang, t("mail.reauth.subject", code), []block{
		{Text: t("mail.hello")},
		{Text: t("mail.reauth.intro")},
		{Text: SpacedCode(code), Code: true},
		{Text: t("mail.reauth.works")},
		{Text: t("mail.reauth.not_you")},
	})
}

// ConfirmAccountPage is where the link in email E goes.
const ConfirmAccountPage = "/account-bevestigen"

func init() {
	englishPages[ConfirmAccountPage] = "/en/confirm-account"
}

// CodeSignIn is the email of a code sign-in (#33): no link, only the code,
// to sign up a new address (existing false) or sign in to an account.
// agent is the AI agent that asked, "" for one that didn't say; web is a
// sign-in page that asked, not an agent.
func CodeSignIn(lang i18n.Lang, code string, existing, web bool, agent string) Message {
	t := func(key string, args ...any) string { return i18n.T(lang, key, args...) }
	first := t("mail.signup.welcome")
	if existing {
		first = t("mail.code.sign_in")
	}
	where := t("mail.code.page")
	switch {
	case web:
	case agent != "":
		where = t("mail.code.agent", agent)
	default:
		where = t("mail.code.any_agent")
	}
	notYou := t("mail.signup.not_you")
	if existing {
		notYou = t("mail.code.not_you")
	}
	blocks := []block{
		{Text: t("mail.hello")},
		{Text: first},
		{Text: SpacedCode(code), Code: true},
		{Text: where},
		{Text: t("mail.code.works")},
		{Text: notYou},
	}
	return compose(lang, t("mail.signup.subject", code), blocks)
}

// SpacedCode writes a 6-digit code as "482 913", which is easier to read
// and to type over.
func SpacedCode(code string) string {
	if len(code) != 6 {
		return code
	}
	return code[:3] + " " + code[3:]
}

// SignupCode is email E. The code is also in the subject, so it shows in a
// phone's notification. link is "" when the site's address isn't set.
func SignupCode(lang i18n.Lang, code, link string) Message {
	t := func(key string, args ...any) string { return i18n.T(lang, key, args...) }
	blocks := []block{
		{Text: t("mail.hello")},
		{Text: t("mail.signup.welcome")},
		{Text: SpacedCode(code), Code: true},
	}
	if link != "" {
		blocks = append(blocks,
			block{Text: t("mail.signup.type_or_click")},
			block{Text: t("mail.signup.button"), URL: link, Button: true})
	} else {
		blocks = append(blocks, block{Text: t("mail.signup.type")})
	}
	blocks = append(blocks,
		block{Text: t("mail.signup.works")},
		block{Text: t("mail.signup.not_you")})
	return compose(lang, t("mail.signup.subject", code), blocks)
}

// AccountExists is email F: someone signed up with an address that already
// has an account. An admin can't use the reset form, and a deleted account is
// restored by signing in (#17).
func AccountExists(lang i18n.Lang, site string, when time.Time, admin, deleted bool) Message {
	t := func(key string, args ...any) string { return i18n.T(lang, key, args...) }
	day, clock := dutchTime(lang, when)
	blocks := []block{
		{Text: t("mail.hello")},
		{Text: t("mail.exists.tried", day, clock)},
	}
	if deleted {
		blocks = append(blocks, block{Text: t("mail.exists.deleted")})
	}
	blocks = append(blocks, block{Text: t("mail.exists.login"), URL: site + PageIn(lang, LoginPage)})
	if admin {
		blocks = append(blocks, block{Text: t("mail.exists.forgot_admin")})
	} else {
		blocks = append(blocks, block{Text: t("mail.exists.forgot"), URL: site + PageIn(lang, ForgotPasswordPage)})
	}
	blocks = append(blocks, block{Text: t("mail.exists.not_you")})
	return compose(lang, t("mail.exists.subject"), blocks)
}

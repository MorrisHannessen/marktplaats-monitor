package mail

import (
	"time"

	"marktplaats-monitor/internal/i18n"
)

// The emails of the account page (#17).
const (
	KindEmailChange     Kind = "email_change"
	KindEmailChanged    Kind = "email_changed"
	KindAccountDeleted  Kind = "account_deleted"
	KindAccountRestored Kind = "account_restored"
)

// The pages these emails link to, by their Dutch path.
const (
	ConfirmEmailPage = "/e-mail-bevestigen"
	UndoEmailPage    = "/e-mail-terugzetten"
	LoginPage        = "/inloggen"
)

func init() {
	englishPages[ConfirmEmailPage] = "/en/confirm-email"
	englishPages[UndoEmailPage] = "/en/undo-email"
	englishPages[LoginPage] = "/en/log-in"
}

// TokenLink is a link to a page with a token after #, like ResetLink: the
// browser never sends it to the server, and opening the page uses nothing.
func TokenLink(site string, lang i18n.Lang, page, token string) string {
	return site + PageIn(lang, page) + "#t=" + token
}

// EmailChange goes to the new address (#17, email K).
func EmailChange(lang i18n.Lang, link string) Message {
	t := func(key string, args ...any) string { return i18n.T(lang, key, args...) }
	return compose(lang, t("mail.email_change.subject"), []block{
		{Text: t("mail.hello")},
		{Text: t("mail.email_change.asked")},
		{Text: t("mail.email_change.button"), URL: link, Button: true},
		{Text: t("mail.email_change.works")},
		{Text: t("mail.email_change.not_you")},
	})
}

// EmailChanged goes to the old address once the change is confirmed, with a
// link that changes it back and signs everyone out (#17, email L).
func EmailChanged(lang i18n.Lang, newAddress, undoLink string, when time.Time) Message {
	t := func(key string, args ...any) string { return i18n.T(lang, key, args...) }
	day, clock := dutchTime(lang, when)
	return compose(lang, t("mail.email_changed.subject"), []block{
		{Text: t("mail.hello")},
		{Text: t("mail.email_changed.when", day, clock, newAddress)},
		{Text: t("mail.email_changed.not_you")},
		{Text: t("mail.email_changed.button"), URL: undoLink, Button: true},
		{Text: t("mail.email_changed.works")},
	})
}

// AccountDeleted goes after a delete (#17, email M). Signing in restores the
// account; the reset form works for a deleted account too.
func AccountDeleted(lang i18n.Lang, site string, when time.Time) Message {
	t := func(key string, args ...any) string { return i18n.T(lang, key, args...) }
	day, clock := dutchTime(lang, when)
	return compose(lang, t("mail.deleted.subject"), []block{
		{Text: t("mail.hello")},
		{Text: t("mail.deleted.when", day, clock)},
		{Text: t("mail.deleted.undo"), URL: site + PageIn(lang, LoginPage), OwnLine: true},
		{Text: t("mail.deleted.not_you"), URL: site + PageIn(lang, ForgotPasswordPage), OwnLine: true},
	})
}

// AccountDeletedByAdmin goes when an admin deleted the account on the
// Gebruikers page. It doesn't say "you deleted", and offers the restore only
// when signing in can do it: a blocked account can't sign in.
func AccountDeletedByAdmin(lang i18n.Lang, site string, when time.Time, canRestore bool) Message {
	t := func(key string, args ...any) string { return i18n.T(lang, key, args...) }
	day, clock := dutchTime(lang, when)
	blocks := []block{{Text: t("mail.hello")}, {Text: t("mail.deleted_by_admin.when", day, clock)}}
	if canRestore {
		blocks = append(blocks, block{Text: t("mail.deleted_by_admin.undo"), URL: site + PageIn(lang, LoginPage), OwnLine: true})
	}
	blocks = append(blocks, block{Text: t("mail.deleted_by_admin.contact"), URL: site + PageIn(lang, ContactPage), OwnLine: true})
	return compose(lang, t("mail.deleted.subject"), blocks)
}

// AccountRestored goes after signing in restored a deleted account.
func AccountRestored(lang i18n.Lang, site string) Message {
	t := func(key string, args ...any) string { return i18n.T(lang, key, args...) }
	return compose(lang, t("mail.restored.subject"), []block{
		{Text: t("mail.hello")},
		{Text: t("mail.restored.text")},
		{Text: t("mail.restored.not_you"), URL: site + PageIn(lang, ForgotPasswordPage), OwnLine: true},
	})
}

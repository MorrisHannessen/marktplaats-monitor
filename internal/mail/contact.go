package mail

import "marktplaats-monitor/internal/i18n"

// KindContact is a message from the question form on the homepage ("Nog
// vragen?"), to the site's own address (CONTACT_EMAIL).
const KindContact Kind = "contact"

// Contact is the email a visitor's message becomes. We read it ourselves, so
// it is in Dutch whatever the visitor's language; lang is the language of the
// page they wrote from, to answer in. The visitor's address goes in the
// envelope's Reply-To too, so Beantwoorden answers them. message keeps its
// line breaks; the HTML escapes it like everything else.
func Contact(from string, lang i18n.Lang, message string) Message {
	t := func(key string, args ...any) string { return i18n.T(i18n.NL, key, args...) }
	language := t("mail.contact.lang_nl")
	if lang == i18n.EN {
		language = t("mail.contact.lang_en")
	}
	return compose(i18n.NL, t("mail.contact.subject", from), []block{
		{Text: t("mail.contact.intro")},
		{Text: t("mail.contact.from", from)},
		{Text: t("mail.contact.lang", language)},
		{Text: message, Lines: true},
	})
}

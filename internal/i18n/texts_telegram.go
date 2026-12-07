package i18n

// Texts of an account's own Telegram link: the bot's messages, in plain text
// (internal/monitor/telegram_updates.go), and the errors of its routes
// (internal/web/telegram_routes.go).
var _ = register(map[string][2]string{
	// %s is the account's email address.
	"telegram.bot.linked": {"Gekoppeld. Je krijgt hier meldingen voor %s.", "Linked. You'll get alerts here for %s."},
	// The button under it, back to the site.
	"telegram.bot.back": {"Terug naar Marktplaats Monitor", "Back to Marktplaats Monitor"},
	// Above the example alert sent after linking, and its label.
	"telegram.bot.sample":       {"Zo ziet een melding eruit. Dit is een voorbeeld, geen echte advertentie.", "This is what an alert looks like. It's an example, not a real listing."},
	"telegram.bot.sample_label": {"Voorbeeld", "Example"},
	// %s is a list of products.
	"telegram.bot.alerts_on": {"Meldingen staan aan voor %s.", "Alerts are on for %s."},
	// The product's name and its maximum price.
	"telegram.bot.product_max": {"%s (tot %s)", "%s (up to %s)"},
	// How many more products there are than the list names.
	"telegram.bot.more":      {"en nog %d", "and %d more"},
	"telegram.bot.stop_hint": {"Typ /ontkoppel om te ontkoppelen.", "Type /unlink to unlink."},
	"telegram.bot.code_old":  {"Deze link werkt niet meer. Kies op je dashboard opnieuw Koppel Telegram.", "This link no longer works. Pick Connect Telegram again on your dashboard."},
	"telegram.bot.unlinked":  {"Ontkoppeld. Je krijgt hier geen meldingen meer. Opnieuw koppelen kan op je dashboard.", "Unlinked. You won't get alerts here any more. You can link again on your dashboard."},
	"telegram.bot.help":      {"Ik stuur alleen meldingen.", "I only send alerts."},
	// %s is the site's address.
	"telegram.bot.help_site": {"Ik stuur alleen meldingen. Je producten en instellingen staan op %s.", "I only send alerts. Your products and settings are at %s."},
	"telegram.bot.test":      {"Testmelding van Marktplaats Monitor. Hier komen de meldingen voor %s.", "Test alert from Marktplaats Monitor. Alerts for %s will arrive here."},
	// The chat's account, then the link's, both masked (#115).
	"telegram.bot.owned": {"Deze chat hoort bij %s, en deze link is voor %s. Niets veranderd. Wil je de chat aan dat andere account koppelen? Stuur eerst /ontkoppel en tik dan opnieuw op de link; werkt die niet meer, maak dan op je dashboard een nieuwe. Ken je dat account niet, doe dan niets.", "This chat belongs to %s, and this link is for %s. Nothing changed. To link the chat to that other account, send /unlink first, then tap the link again; if it no longer works, make a new one on your dashboard. If you don't know that account, do nothing."},

	// The account's email address. Sent to the chat a new link replaced.
	"telegram.bot.replaced": {"%s is nu aan een andere Telegram-chat gekoppeld, en deze chat krijgt geen meldingen of vragen meer. Was jij dit niet? Wijzig je wachtwoord en koppel Telegram opnieuw op je dashboard.",
		"%s is now linked to another Telegram chat, and this chat gets no more alerts or questions. Wasn't this you? Change your password and link Telegram again on your dashboard."},
	// #107: a clean-up of the account unlinked the chat.
	"telegram.bot.unlinked_secured": {"Telegram is losgekoppeld van %s: het account is overal uitgelogd, door jou of een beheerder, of heeft een nieuw wachtwoord. Deze chat krijgt geen meldingen of vragen meer. Koppel Telegram opnieuw op je dashboard als je dat wilt. Was jij dit niet? Wijzig je wachtwoord.",
		"Telegram is unlinked from %s: the account was signed out everywhere, by you or an admin, or has a new password. This chat gets no more alerts or questions. Link Telegram again on your dashboard if you want. Wasn't this you? Change your password."},
	"telegram.bot.unlinked_dashboard": {"Telegram is losgekoppeld van %s, en deze chat krijgt geen meldingen of vragen meer. Was jij dit niet? Wijzig je wachtwoord en koppel Telegram opnieuw op je dashboard.",
		"Telegram is unlinked from %s, and this chat gets no more alerts or questions. Wasn't this you? Change your password and link Telegram again on your dashboard."},
	"telegram.link_browser_only": {"Met de AI-koper aan koppel je Telegram alleen op het dashboard zelf, niet via een AI-agent.", "With the AI buyer on, you link Telegram on the dashboard itself, not through an AI agent."},

	"telegram.link_limit":   {"Je hebt dit al een paar keer geprobeerd. Probeer het over een uur opnieuw.", "You've tried this a few times already. Try again in an hour."},
	"telegram.link_first":   {"Koppel eerst Telegram.", "Connect Telegram first."},
	"telegram.link_error":   {"Er ging iets mis met de Telegram-koppeling. Probeer het opnieuw.", "Something went wrong with the Telegram link. Try again."},
	"telegram.no_bot":       {"Telegram is nog niet ingesteld.", "Telegram isn't set up yet."},
	"telegram.test_failed":  {"We konden de testmelding niet versturen. Probeer het opnieuw.", "We couldn't send the test alert. Try again."},
	"telegram.test_refused": {"Telegram nam het bericht niet aan. Probeer het later opnieuw.", "Telegram didn't accept the message. Try again later."},
})

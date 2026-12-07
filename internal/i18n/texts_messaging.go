package i18n

// Texts of the seller message drafts and the Telegram connection.
var _ = register(map[string][2]string{
	// Why a draft was cancelled. Older rows hold the English text; the store
	// maps it to these keys (store.plainNotes).
	"messaging.cancelled_by_you":     {"Door jou geannuleerd", "Cancelled by you"},
	"messaging.settings_changed":     {"Productinstellingen gewijzigd", "Product settings changed"},
	"messaging.product_archived":     {"Product gearchiveerd", "Product archived"},
	"messaging.account_disconnected": {"Account losgekoppeld", "Account disconnected"},

	// Saving and testing the Telegram connection.
	"telegram.token_invalid":   {"Vul een geldige bottoken van BotFather in.", "Enter a valid Telegram bot token from BotFather."},
	"telegram.token_refused":   {"Telegram kent deze bottoken niet. Check hem bij BotFather.", "Telegram doesn't know this bot token. Check it at BotFather."},
	"telegram.unreachable":     {"We konden Telegram niet bereiken. Probeer het opnieuw.", "We couldn't reach Telegram. Try again."},
	"telegram.rejected":        {"Telegram weigerde het verzoek. Check de bottoken.", "Telegram rejected the request. Check the bot token."},
	"telegram.chat_id_missing": {"De chat-ID van Telegram ontbreekt.", "The Telegram chat ID is missing."},
	"telegram.unexpected":      {"Telegram gaf een onverwacht antwoord. Probeer het opnieuw.", "Telegram sent an unexpected answer. Try again."},
})

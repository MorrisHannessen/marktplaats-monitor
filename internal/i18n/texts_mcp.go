package i18n

// Texts of /mcp, the tools for AI agents, and of the keys they use
// (internal/web/mcp.go, mcp_tools.go). An agent shows them to its user.
var _ = register(map[string][2]string{
	// %d is how many keys an account may have.
	"mcp.key_limit": {"Je hebt al %d sleutels. Trek er eerst een in.", "You already have %d keys. Revoke one first."},
	// set_alerts and get_updates: where alerts go now, as the agent tells its user.
	"mcp.alerts_both":     {"Je krijgt nieuwe deals nu op Telegram en per e-mail.", "You now get new deals on Telegram and by email."},
	"mcp.alerts_email":    {"Je krijgt nieuwe deals nu per e-mail, hooguit eens per tien minuten.", "You now get new deals by email, at most once every ten minutes."},
	"mcp.alerts_telegram": {"Je krijgt nieuwe deals nu alleen op Telegram.", "You now get new deals on Telegram only."},
	"mcp.alerts_mail_off": {"Meldingen per e-mail staan aan, maar de server stuurt nu geen e-mail. Ze komen weer zodra e-mail werkt.", "Alerts by email are on, but the server sends no email right now. They come again once email works."},
	"mcp.alerts_none":     {"Je krijgt nu geen meldingen. Je agent kan nog wel vragen wat er nieuw is.", "You get no alerts now. Your agent can still ask what's new."},
	"mcp.since_invalid":   {"Geef since als een tijd zoals 2026-11-16T08:00:00Z.", "Give since as a time like 2026-11-16T08:00:00Z."},
	"mcp.since_too_old":   {"since mag hooguit 7 dagen terug: de lijst gaat niet verder terug.", "since may be at most 7 days ago: the list doesn't go back further."},
	"mcp.key_not_found":   {"Deze sleutel bestaat niet meer.", "This key no longer exists."},
	// Signing in or up with a code from the email (code_signin.go): the
	// answers an agent shows its user, and the sign-in page's errors.
	"code.terms":        {"Lees de voorwaarden en het privacybeleid en ga ermee akkoord om verder te gaan.", "Read the terms and the privacy policy and agree to them to go on."},
	"code.deleted":      {"Dit account is verwijderd. Log binnen 30 dagen na het verwijderen op de site in met je wachtwoord om het te herstellen.", "This account was deleted. Log in on the site with your password within 30 days of the deletion to restore it."},
	"code.sent":         {"Er is een code gestuurd naar %s. Hij werkt één uur.", "A code was sent to %s. It works for one hour."},
	"code.made":         {"Account gemaakt. Je agent heeft nu een eigen sleutel (eindigt op %s). Intrekken kan altijd bij Profiel.", "Account made. Your agent now has a key of its own (ending in %s). You can revoke it any time on your profile."},
	"code.locked":       {"Te vaak een verkeerde code. Probeer het morgen opnieuw, of kies een wachtwoord met Wachtwoord vergeten en log daarmee in.", "Too many wrong codes. Try again tomorrow, or choose a password with Forgot password and log in with it."},
	"code.day_limit":    {"Je hebt vandaag al genoeg codes gekregen. Gebruik een van de laatste drie, of probeer het morgen opnieuw.", "You've had enough codes for today. Use one of the last three, or try again tomorrow."},
	"code.admin":        {"Een beheerder logt in met het wachtwoord, niet met een code.", "An admin logs in with the password, not with a code."},
	"code.password_set": {"Je account heeft al een wachtwoord. Wijzig het met je huidige wachtwoord.", "Your account already has a password. Change it with your current password."},
	"code.signed_in":    {"Je bent ingelogd. Je agent heeft nu een eigen sleutel (eindigt op %s). Intrekken kan altijd bij Profiel.", "You're logged in. Your agent now has a key of its own (ending in %s). You can revoke it any time on your profile."},
	// The consent page for apps that sign in with OAuth (oauth.go).
	"oauth.client_unknown":   {"Deze app kennen we niet. Begin opnieuw in de app die je wilt koppelen.", "We don't know this app. Start again in the app you want to connect."},
	"oauth.client_busy":      {"We kunnen deze app nu niet controleren. Probeer het over tien minuten opnieuw.", "We can't check this app right now. Try again in ten minutes."},
	"oauth.redirect_unknown": {"Deze app wil je naar een adres sturen dat hij niet heeft opgegeven. Begin opnieuw in de app die je wilt koppelen.", "This app wants to send you to an address it didn't register. Start again in the app you want to connect."},
	"oauth.grant_not_found":  {"Deze koppeling bestaat niet meer.", "This connection no longer exists."},
	// The key or app the agent came with was revoked while it asked (#158).
	"mcp.access_ended": {"Deze sleutel of app is ingetrokken. Maak een nieuwe sleutel of koppel de app opnieuw.", "This key or app was revoked. Make a new key or connect the app again."},
	// %d is how many tool calls an account may make a minute.
	"mcp.too_many_calls": {"Te veel verzoeken: een agent mag %d keer per minuut iets doen. Probeer het over een minuut opnieuw.", "Too many requests: an agent may do something %d times a minute. Try again in a minute."},
	// The swap (#15), for the agent and its user: the product the account
	// follows, twice, then its ID. replace_product_id is the tool's argument.
	"mcp.swap":              {"Je volgt al %s. Een gewoon account volgt één product. Vraag of %s vervangen moet worden, en probeer het dan opnieuw met replace_product_id: %s.", "You already follow %s. A normal account follows one product. Ask whether %s should be replaced, then try again with replace_product_id: %s."},
	"mcp.listing_not_found": {"Deze advertentie staat niet bij de gevonden advertenties van dit product.", "This listing isn't among the listings found for this product."},
	"mcp.distance_invalid":  {"Kies een afstand tussen 1 en 1000 km, of 0 voor heel Nederland.", "Pick a distance between 1 and 1000 km, or 0 for all of the Netherlands."},
	// %s is the price check's job ID.
	"mcp.price_check_waiting": {"De prijscheck loopt nog. Vraag het resultaat zo op met job_id %s.", "The price check is still running. Ask for the result in a moment with job_id %s."},
})

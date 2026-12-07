package i18n

// Texts of internal/web: the errors and status messages of its routes.
// (The page shell and the first web.* texts are in texts_web.go.)
var _ = register(map[string][2]string{
	// Signing in and up.
	"web.signin_limit": {"Te veel pogingen. Wacht een minuut en probeer het opnieuw.", "Too many sign-in attempts. Wait a minute and try again."},
	// Too many password hashes wait at once (store.AcquireHash, #92).
	"web.hash_busy":        {"Het is nu erg druk. Probeer het zo opnieuw.", "It's very busy right now. Try again in a moment."},
	"web.signin_incorrect": {"Dit e-mailadres of wachtwoord klopt niet.", "Incorrect email or password."},
	"web.signup_limit":     {"Te veel nieuwe accounts vanaf deze verbinding. Probeer het later opnieuw.", "Too many new accounts from this connection. Try again later."},
	"web.reset_limit":      {"Te veel aanvragen vanaf deze verbinding. Probeer het over een uur opnieuw.", "Too many requests from this connection. Try again in an hour."},
	"web.signin_required":  {"Log in om verder te gaan.", "Sign in to continue."},
	"web.admin_only":       {"Alleen beheerders kunnen dit gebruiken.", "Only admins can use this."},

	// The question form on the homepage ("Nog vragen?").
	"contact.email_invalid": {"Vul een geldig e-mailadres in, zodat we je kunnen antwoorden.", "Enter a valid email address, so we can answer you."},
	"contact.message_short": {"Schrijf iets meer: minimaal %d tekens.", "Write a little more: at least %d characters."},
	"contact.message_long":  {"Je bericht is te lang: maximaal %d tekens.", "Your message is too long: at most %d characters."},
	"contact.busy":          {"Er komen nu te veel berichten binnen. Mail ons liever rechtstreeks: het adres staat op de contactpagina.", "We're getting too many messages right now. Please email us directly: the address is on the contact page."},
	"contact.limit":         {"Te veel berichten vanaf deze verbinding. Probeer het over een uur opnieuw.", "Too many messages from this connection. Try again in an hour."},

	// Requests.
	"web.host_not_allowed":     {"Open deze app via localhost of een host uit APP_HOSTS.", "Use localhost, or a host in APP_HOSTS, to access this app."},
	"web.cross_origin":         {"Verzoeken van een andere site zijn niet toegestaan.", "Cross-origin requests are not allowed."},
	"web.json_only":            {"Stuur application/json.", "Use application/json."},
	"web.json_invalid":         {"Ongeldig JSON-verzoek: %s", "Invalid JSON request: %s"},
	"web.json_one":             {"Stuur één JSON-object.", "Send one JSON object."},
	"web.action_invalid":       {"De actie moet start of pause zijn.", "Action must be start or pause."},
	"web.deal_offset_invalid":  {"Ongeldige offset voor de deals.", "Invalid deal offset."},
	"web.deal_view_invalid":    {"Ongeldige weergave voor de deals.", "Invalid deal view."},
	"web.history_days_invalid": {"Kies 30 of 90 dagen voor de prijsgeschiedenis.", "Choose 30 or 90 days for the price history."},
	// No full stop: the app adds that it applies to every product.
	"web.resumed": {"Stopreden gewist, de wachttijd blijft staan", "Stop reason cleared; cooldown preserved"},

	// The AI scam check.
	"web.ai_unavailable":    {"De AI-scamcheck is niet beschikbaar.", "The AI scam check is not available."},
	"web.ai_test_sent":      {"Testmelding verstuurd. Kijk in Telegram.", "Test alert sent. Check Telegram."},
	"web.ai_key_shape":      {"Plak een API-sleutel van OpenAI: die begint met sk-.", "Paste an OpenAI API key: it starts with sk-."},
	"web.ai_key_admin":      {"Dit is een beheersleutel van OpenAI. Maak een sleutel voor het project.", "This is an OpenAI admin key. Create a key for the project."},
	"web.ai_key_invalid":    {"Deze sleutel werkt niet.", "This key doesn't work."},
	"web.ai_key_forbidden":  {"Deze sleutel mist rechten: zet Models op Read en Responses op Write.", "This key lacks permissions: set Models to Read and Responses to Write."},
	"web.ai_key_no_model":   {"Deze sleutel heeft geen toegang tot %s.", "This key has no access to %s."},
	"web.ai_unreachable":    {"Kon OpenAI niet bereiken. Probeer het zo opnieuw.", "Couldn't reach OpenAI. Try again in a moment."},
	"web.ai_model_no_price": {"Geen prijs bekend voor %s. Zet hem eerst in AI_PRICES in .env, zodat het dagbudget klopt.", "No price known for %s. Add it to AI_PRICES in .env first, so the daily budget counts right."},
	"web.ai_model_invalid": {"Vul een modelnaam in van hoogstens 64 tekens: letters, cijfers en . _ : -, te beginnen met een letter of cijfer. Leeg is het standaardmodel.",
		"Enter a model name of up to 64 characters: letters, digits and . _ : -, starting with a letter or digit. Empty is the default model."},

	// The price checker.
	"web.price_check_query":     {"Vul een productnaam in van 2 tot 150 tekens.", "Enter a product name between 2 and 150 characters."},
	"web.price_check_stopped":   {"Zoeken is even gestopt. Probeer het later opnieuw.", "Search has stopped for now. Try again later."},
	"web.price_check_busy":      {"Er loopt al een prijscheck. Wacht op de uitkomst.", "A price check is already running. Wait for its result."},
	"web.price_check_limit":     {"Je hebt dit uur veel prijschecks gedaan. Probeer het later opnieuw.", "You ran many price checks this hour. Try again later."},
	"web.price_check_not_found": {"Deze prijscheck bestaat niet.", "Price check not found."},

	// Seller messages.
	"web.message_cursor_invalid": {"Ongeldige cursor voor de berichten.", "Invalid message cursor."},
	"web.message_id_invalid":     {"Ongeldige bericht-ID.", "Invalid message ID."},
	"web.draft_gone":             {"Dit concept is niet meer beschikbaar. Ververs de berichten.", "This draft is no longer available. Refresh the messages."},

	// The Marktplaats account.
	"web.mp_not_configured":    {"Stel eerst de API-gegevens van Marktplaats en een geregistreerde lokale callback in.", "Configure Marktplaats API client credentials and a registered local callback first."},
	"web.mp_wrong_host":        {"Open de app via de host en poort uit MARKTPLAATS_REDIRECT_URI.", "Open the app using the host and port in MARKTPLAATS_REDIRECT_URI."},
	"web.mp_check_failed":      {"De koppeling met je account kon niet worden gecheckt. Probeer het opnieuw.", "Cannot check the account connection. Try again."},
	"web.mp_state_invalid":     {"De koppeling met je account is verlopen of ongeldig. Ga terug naar de app en koppel opnieuw.", "Account connection expired or invalid. Return to the app and reconnect."},
	"web.mp_save_failed":       {"Je account kon niet worden opgeslagen. Koppel het opnieuw.", "Cannot save the account. Reconnect."},
	"web.mp_integration_off":   {"De koppeling met een Marktplaats-account is niet ingesteld.", "Account integration is not configured."},
	"web.mp_connect_first":     {"Koppel eerst je account.", "Connect your account first."},
	"web.mp_refresh_failed":    {"Vernieuwen van je account is mislukt. Koppel je Marktplaats-account opnieuw.", "Account refresh failed. Reconnect your Marktplaats account."},
	"web.mp_refresh_save":      {"Het vernieuwde account kon niet worden opgeslagen. Koppel het opnieuw.", "Cannot save the refreshed account. Reconnect."},
	"web.mp_auth_unreachable":  {"Marktplaats was niet bereikbaar voor de autorisatie. Koppel opnieuw om het nog eens te proberen.", "Marktplaats authorization could not be reached. Reconnect to retry."},
	"web.mp_auth_rejected":     {"Marktplaats weigerde de autorisatie. Check je API-toegang en koppel opnieuw.", "Marktplaats rejected authorization. Check your API access and reconnect."},
	"web.mp_auth_unexpected":   {"Onverwacht antwoord op de autorisatie. Koppel opnieuw.", "Unexpected authorization response. Reconnect."},
	"web.mp_identity_failed":   {"Je Marktplaats-account kon niet worden gecontroleerd.", "Cannot verify the Marktplaats account."},
	"web.mp_identity_redirect": {"Onverwachte doorverwijzing bij het controleren van je account.", "Unexpected account redirect."},
})

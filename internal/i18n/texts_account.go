package i18n

// Texts of accounts and products (internal/store, internal/monitor): the
// errors of signing up and of managing products.
var _ = register(map[string][2]string{
	// Accounts.
	"account.exists":        {"Er is al een account met dit e-mailadres. Log in.", "An account with this email already exists. Sign in instead."},
	"account.email_invalid": {"Vul een geldig e-mailadres in.", "Enter a valid email address."},
	// The sign-up's code and link (#18).
	"signup.code_wrong":      {"Deze code klopt niet. Nog %d pogingen.", "This code isn't right. %d tries left."},
	"signup.code_wrong_one":  {"Deze code klopt niet. Nog 1 poging.", "This code isn't right. 1 try left."},
	"signup.code_used_up":    {"Te vaak een verkeerde code. Stuur een nieuwe code.", "Too many wrong codes. Send a new code."},
	"signup.code_pending":    {"Er is al een code naar dit adres gestuurd om in te loggen. Gebruik die code, of probeer het over een uur opnieuw.", "A sign-in code was already sent to this address. Use that code, or try again in an hour."},
	"signup.code_locked":     {"Vandaag zijn te vaak verkeerde codes voor dit adres ingetypt. Probeer het morgen opnieuw.", "Too many wrong codes were typed for this address today. Try again tomorrow."},
	"signup.code_expired":    {"Deze code is verlopen. Stuur een nieuwe code.", "This code has expired. Send a new code."},
	"signup.done":            {"Je account is al bevestigd, op een ander apparaat. Log hier in.", "Your account was already confirmed, on another device. Log in here."},
	"signup.gone":            {"Deze aanmelding werkt niet meer. Maak je account opnieuw aan.", "This sign-up no longer works. Make your account again."},
	"signup.link_invalid":    {"Deze link werkt niet meer. Een link werkt één uur, en alleen de nieuwste.", "This link no longer works. A link works for one hour, and only the newest one."},
	"signup.wrong_password":  {"Dit wachtwoord klopt niet. Gebruik het wachtwoord dat je bij het aanmelden koos.", "This password isn't right. Use the password you chose when you signed up."},
	"signup.resend_wait":     {"Je kunt over %d seconden opnieuw sturen.", "You can send again in %d seconds."},
	"signup.email_limit":     {"Je kreeg dit uur al drie codes. Probeer het later opnieuw.", "You already got three codes this hour. Try again later."},
	"account.password_short": {"Gebruik een wachtwoord van minimaal 10 tekens.", "Use a password of at least 10 characters."},
	// A password reset link (#16) that is expired, used or replaced by a newer one.
	"account.reset_link_invalid": {"Deze link werkt niet meer. Vraag een nieuwe aan.", "This link no longer works. Ask for a new one."},
	// Proving it's you again (#107).
	"account.reauth_needed":    {"Bevestig eerst dat jij het bent.", "First confirm it's you."},
	"account.reauth_code_gone": {"Deze code werkt niet meer. Vraag een nieuwe aan.", "This code no longer works. Ask for a new one."},
	"account.reauth_choose":    {"Typ je wachtwoord of de code uit je mail.", "Type your password or the code from your email."},
	// The account page (#17).
	"account.wrong_password":     {"Dit wachtwoord klopt niet.", "This password is incorrect."},
	"account.password_rule":      {"Gebruik een wachtwoord van minimaal 10 tekens, en niet je huidige.", "Use a password of at least 10 characters, and not your current one."},
	"account.same_email":         {"Dit is al je e-mailadres.", "This is already your email address."},
	"account.email_change_limit": {"Je hebt net al een paar links gekregen. Probeer het over een uur opnieuw.", "You've just had a few links. Try again in an hour."},
	"account.no_pending_email":   {"Er wacht geen nieuw e-mailadres op bevestiging.", "No new email address is waiting for confirmation."},
	"account.admin_on_server":    {"Je bent beheerder. Draai eerst remove-admin op de server; daarna kun je je account hier verwijderen.", "You're an admin. Run remove-admin on the server first; then you can delete your account here."},
	"account.email_link_invalid": {"Deze link werkt niet meer. Vraag op je accountpagina een nieuwe aan.", "This link no longer works. Ask for a new one on your account page."},
	"account.undo_link_invalid":  {"Deze link werkt niet meer. Een link om terug te zetten werkt 7 dagen en één keer.", "This link no longer works. A link to change it back works once, for 7 days."},
	"account.email_taken":        {"Dit e-mailadres hoort al bij een ander account. Kies op je accountpagina een ander adres.", "This email address belongs to another account. Choose another address on your account page."},
	// Without APP_URL no link can be made (#17).
	"account.email_change_unavailable": {"Je e-mailadres wijzigen werkt nu niet. Probeer het later opnieuw.", "Changing your email address doesn't work right now. Try again later."},
	"account.deleted":                  {"Je account is verwijderd.", "Your account has been deleted."},
	// Deleted more than 30 days ago (#113): store.RestoreWindow.
	"account.restore_expired":     {"Je account is meer dan 30 dagen geleden verwijderd en kan niet meer worden hersteld. Wil je het toch terug? Vraag het via Contact.", "Your account was deleted more than 30 days ago and can no longer be restored. Still want it back? Ask through Contact."},
	"account.price_check_deleted": {"Je account is verwijderd.", "Your account has been deleted."},
	// An admin blocked the account; only its right password sees this.
	"account.blocked": {"Dit account is geblokkeerd. Denk je dat dit niet klopt? Neem contact met ons op.", "This account is blocked. Think this is a mistake? Get in touch with us."},

	// The admin page for accounts.
	"admin.not_found":         {"Dit account bestaat niet (meer).", "This account doesn't exist (any more)."},
	"admin.self":              {"Dat doe je voor je eigen account op je accountpagina.", "Do that for your own account on your account page."},
	"admin.target_admin":      {"Maak dit account eerst weer gewone gebruiker met remove-admin op de server.", "Make this account a normal user first with remove-admin on the server."},
	"admin.target_deleted":    {"Dit account is verwijderd. Het komt pas terug als de eigenaar weer inlogt.", "This account is deleted. It only comes back when its owner signs in again."},
	"admin.target_blocked":    {"Dit account is geblokkeerd. Deblokkeer het eerst.", "This account is blocked. Unblock it first."},
	"admin.reset_recent":      {"Dit account kreeg het afgelopen uur al %d resetlinks. Probeer het later opnieuw.", "This account already got %d reset links in the last hour. Try again later."},
	"admin.reset_unavailable": {"Resetlinks sturen werkt nu niet: APP_URL is niet ingesteld op de server.", "Sending reset links doesn't work right now: APP_URL isn't set on the server."},

	// Products (watches).
	"watch.not_found":          {"Dit product bestaat niet (meer). Ga terug naar het dashboard.", "Product not found. Return to the dashboard."},
	"watch.start_paused":       {"Een nieuw product begint gepauzeerd. Zet het aan nadat je het hebt opgeslagen.", "New products start paused. Start monitoring after saving."},
	"watch.account_limit":      {"Met een gewoon account volg je één product tegelijk. Vervang je huidige product, of archiveer het eerst.", "With a normal account you follow one product at a time. Replace your current product, or archive it first."},
	"watch.total_limit":        {"Er kunnen maximaal %d producten tegelijk gevolgd worden.", "A maximum of %d products is supported."},
	"watch.drafts_unavailable": {"Berichtconcepten zijn nog niet beschikbaar voor je account.", "Message drafts are not available for your account yet."},
	"watch.no_telegram":        {"Koppel Telegram, anders kan dit product geen meldingen sturen.", "Connect Telegram before this product can send alerts."},
	"watch.stopped":            {"Zoeken is gestopt: %s", "The monitor is stopped: %s"},
	"watch.check_running":      {"Er loopt al een check.", "A check is already running."},
	"watch.check_queued":       {"Er staat al een check klaar.", "A check is already queued."},
	"watch.cooldown":           {"Wacht nog %d seconden tot de volgende check kan.", "Wait %d seconds for the current cooldown."},
	"watch.conflict":           {"De instellingen zijn in een ander tabblad gewijzigd. Laad de opgeslagen instellingen en probeer het opnieuw.", "Settings changed in another tab. Reload the saved settings before trying again."},
})

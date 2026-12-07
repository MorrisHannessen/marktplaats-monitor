package i18n

// Texts of the emails the app sends (internal/mail), and of the password reset
// (#16) that sends them.
var _ = register(map[string][2]string{
	// The reset link (#16, email G).
	"mail.reset.subject": {"Kies een nieuw wachtwoord", "Choose a new password"},
	"mail.hello":         {"Hoi,", "Hi,"},
	"mail.reset.asked":   {"Je vroeg om een nieuw wachtwoord voor je account bij Marktplaats Monitor (%s).", "You asked for a new password for your Marktplaats Monitor account (%s)."},
	"mail.reset.button":  {"Nieuw wachtwoord kiezen", "Choose a new password"},
	"mail.reset.works":   {"De link werkt één uur en één keer.", "The link works once, for one hour."},
	"mail.reset.not_you": {"Heb je dit niet gevraagd? Dan kun je deze mail negeren. Je wachtwoord blijft hetzelfde.", "Didn't ask for this? Then you can ignore this email. Your password stays the same."},
	"mail.button_broken": {"Werkt de knop niet? Open dan deze link:", "Button not working? Open this link:"},
	"mail.footer":        {"Deze mail is automatisch verstuurd door Marktplaats Monitor.", "Marktplaats Monitor sent this email automatically."},

	// After every password change (#16, email H).
	"mail.changed.subject": {"Je wachtwoord is gewijzigd", "Your password was changed"},
	"mail.changed.when":    {"Het wachtwoord van je account bij Marktplaats Monitor (%s) is op %s om %s gewijzigd. Je bent op al je apparaten uitgelogd.", "The password of your Marktplaats Monitor account (%s) was changed on %s at %s (Dutch time). You've been signed out on all your devices."},
	"mail.changed.not_you": {"Was jij dit niet? Kies dan meteen een nieuw wachtwoord:", "Wasn't this you? Then choose a new password right away:"},
	"mail.changed.tell_us": {"En laat het ons weten via", "And let us know via"},
	// After a change on the account page, where this browser stays signed in.
	"mail.changed.when_others": {"Het wachtwoord van je account bij Marktplaats Monitor (%s) is op %s om %s gewijzigd. Je andere browsers zijn uitgelogd.", "The password of your Marktplaats Monitor account (%s) was changed on %s at %s (Dutch time). Your other browsers have been signed out."},
	"mail.changed.not_you_adm": {"Was jij dit niet? Maak dan meteen een nieuwe link op de server, met reset-password (docs/OPERATIONS.md), en kijk wie er bij de server kan.", "Wasn't this you? Then make a new link on the server right away, with reset-password (docs/OPERATIONS.md), and check who can reach the server."},

	// The account page (#17): K to the new address, L to the old one, M after
	// a delete, and after a restore.
	"mail.email_change.subject":  {"Bevestig je nieuwe e-mailadres", "Confirm your new email address"},
	"mail.email_change.asked":    {"Je wilt je account bij Marktplaats Monitor overzetten naar dit e-mailadres. Bevestig dat met de knop hieronder.", "You want to move your Marktplaats Monitor account to this email address. Confirm it with the button below."},
	"mail.email_change.button":   {"E-mailadres bevestigen", "Confirm email address"},
	"mail.email_change.works":    {"De link werkt 24 uur en één keer.", "The link works once, for 24 hours."},
	"mail.email_change.not_you":  {"Heb je dit niet gevraagd? Dan kun je deze mail negeren. Er verandert niets.", "Didn't ask for this? Then you can ignore this email. Nothing changes."},
	"mail.email_changed.subject": {"Je e-mailadres is gewijzigd", "Your email address was changed"},
	"mail.email_changed.when":    {"Het e-mailadres van je account bij Marktplaats Monitor is op %s om %s gewijzigd naar %s. Je logt voortaan daarmee in.", "The email address of your Marktplaats Monitor account was changed on %s at %s (Dutch time) to %s. From now on you log in with that."},
	"mail.email_changed.not_you": {"Was jij dit niet? Zet het terug en log iedereen uit:", "Wasn't this you? Change it back and sign everyone out:"},
	"mail.email_changed.button":  {"E-mailadres terugzetten", "Change email address back"},
	"mail.email_changed.works":   {"Deze link werkt 7 dagen.", "This link works for 7 days."},
	"mail.deleted.subject":       {"Je account is verwijderd", "Your account has been deleted"},
	"mail.deleted.when":          {"Je hebt je account bij Marktplaats Monitor op %s om %s verwijderd. Je product is gestopt en je bent overal uitgelogd.", "You deleted your Marktplaats Monitor account on %s at %s (Dutch time). Your product has stopped and you've been signed out everywhere."},
	"mail.deleted.undo":          {"Toch niet? Log binnen 30 dagen in en kies Account herstellen:", "Changed your mind? Log in within 30 days and choose Restore account:"},
	"mail.deleted.not_you":       {"Was jij dit niet? Kies dan eerst een nieuw wachtwoord:", "Wasn't this you? Then choose a new password first:"},
	// When an admin deleted the account on the Gebruikers page.
	"mail.deleted_by_admin.when":    {"Een beheerder van Marktplaats Monitor heeft je account op %s om %s verwijderd. Je producten zijn gestopt en je bent overal uitgelogd.", "An admin of Marktplaats Monitor deleted your account on %s at %s (Dutch time). Your products have stopped and you've been signed out everywhere."},
	"mail.deleted_by_admin.undo":    {"Wil je het terug? Log binnen 30 dagen in en kies Account herstellen:", "Want it back? Log in within 30 days and choose Restore account:"},
	"mail.deleted_by_admin.contact": {"Vragen? Neem contact met ons op:", "Questions? Get in touch with us:"},
	"mail.restored.subject":         {"Je account is hersteld", "Your account has been restored"},
	"mail.restored.text":            {"Je account bij Marktplaats Monitor is hersteld.", "Your Marktplaats Monitor account has been restored."},
	"mail.restored.not_you":         {"Was jij dit niet? Kies dan meteen een nieuw wachtwoord:", "Wasn't this you? Then choose a new password right away:"},

	// The sign-up (#18): E with the code to a new address, F to the owner of
	// an address that already has an account.
	"mail.signup.subject":       {"%s is je code voor Marktplaats Monitor", "%s is your Marktplaats Monitor code"},
	"mail.signup.welcome":       {"Welkom bij Marktplaats Monitor. Je code is:", "Welcome to Marktplaats Monitor. Your code is:"},
	"mail.signup.type_or_click": {"Vul hem in op de pagina waar je je account maakte. Of bevestig met de knop:", "Enter it on the page where you made your account. Or confirm with the button:"},
	"mail.signup.type":          {"Vul hem in op de pagina waar je je account maakte.", "Enter it on the page where you made your account."},
	"mail.signup.button":        {"E-mailadres bevestigen", "Confirm email address"},
	"mail.signup.works":         {"De code en de link werken één uur.", "The code and the link work for one hour."},
	"mail.signup.not_you":       {"Heb je geen account gemaakt? Dan kun je deze mail negeren. Er wordt geen account gemaakt.", "Didn't make an account? Then you can ignore this email. No account will be made."},
	// A code sign-in (#33): asked for by an AI agent or on the sign-in page
	// Claude and ChatGPT open. The same subject as E, which agents search for.
	"mail.code.sign_in":   {"Je code om in te loggen bij Marktplaats Monitor is:", "Your code to log in to Marktplaats Monitor is:"},
	"mail.code.agent":     {"Deze code is gevraagd via een AI-agent (%s). Geef hem alleen aan je eigen agent, nooit aan iemand anders.", "This code was asked for through an AI agent (%s). Only give it to your own agent, never to anyone else."},
	"mail.code.any_agent": {"Deze code is gevraagd via een AI-agent. Geef hem alleen aan je eigen agent, nooit aan iemand anders.", "This code was asked for through an AI agent. Only give it to your own agent, never to anyone else."},
	"mail.code.page":      {"Vul hem in op de pagina waar je om de code vroeg.", "Enter it on the page where you asked for it."},
	"mail.code.works":     {"De code werkt één uur.", "The code works for one hour."},
	"mail.code.not_you":   {"Heb jij dit niet gevraagd? Dan kun je deze mail negeren. Zonder deze code logt niemand in.", "Didn't ask for this? Then you can ignore this email. Nobody logs in without this code."},
	// Proving it's you again (#107).
	"mail.reauth.subject": {"%s is je bevestigingscode", "%s is your confirmation code"},
	"mail.reauth.intro":   {"Met deze code bevestig je dat jij het bent, voor een AI-sleutel, een app of je eerste wachtwoord:", "With this code you confirm it's you, for an AI key, an app or your first password:"},
	"mail.reauth.works":   {"De code werkt tien minuten.", "The code works for ten minutes."},
	"mail.reauth.not_you": {"Heb jij dit niet gevraagd? Dan is iemand anders in je account ingelogd. Kies op je profiel Overal uitloggen, en stel een nieuw wachtwoord in.", "Didn't ask for this? Then someone else is logged in to your account. Choose Log out everywhere on your profile, and set a new password."},
	// The alert email (#33): new deals, for an account with email alerts on.
	"mail.alert.single":        {"Nieuw: %s voor %s", "New: %s for %s"},
	"mail.alert.many":          {"%d nieuwe deals", "%d new deals"},
	"mail.alert.many_for":      {"%d nieuwe deals voor %s", "%d new deals for %s"},
	"mail.alert.lead":          {"Er staan nieuwe advertenties voor wat je volgt.", "There are new listings for what you follow."},
	"mail.alert.open":          {"Bekijk op Marktplaats:", "View on Marktplaats:"},
	"mail.alert.caveat":        {"De scamcheck is een schatting, geen garantie. Betaal nooit vooraf via een link van de verkoper.", "The scam check is an estimate, not a guarantee. Never pay up front through a link from the seller."},
	"mail.alert.why":           {"Je krijgt deze mail omdat je meldingen per e-mail aanzette. Uitzetten kan bij Profiel, of vraag het je AI-agent:", "You get this email because you turned on alerts by email. Turn them off on your profile, or ask your AI agent:"},
	"mail.alert.why_no_link":   {"Je krijgt deze mail omdat je meldingen per e-mail aanzette. Uitzetten kan bij Profiel, of vraag het je AI-agent.", "You get this email because you turned on alerts by email. Turn them off on your profile, or ask your AI agent."},
	"mail.exists.subject":      {"Je hebt al een account", "You already have an account"},
	"mail.exists.tried":        {"Iemand, waarschijnlijk jij, probeerde op %s om %s een account te maken met dit e-mailadres. Je hebt al een account bij Marktplaats Monitor.", "Someone, probably you, tried to make an account with this email address on %s at %s (Dutch time). You already have a Marktplaats Monitor account."},
	"mail.exists.deleted":      {"Je account is verwijderd. Log binnen 30 dagen na het verwijderen in om het te herstellen.", "Your account was deleted. Log in within 30 days of the deletion to restore it."},
	"mail.exists.login":        {"Inloggen:", "Log in:"},
	"mail.exists.forgot":       {"Wachtwoord vergeten?", "Forgot your password?"},
	"mail.exists.forgot_admin": {"Wachtwoord vergeten? Maak een link op de server, met reset-password (docs/OPERATIONS.md).", "Forgot your password? Make a link on the server, with reset-password (docs/OPERATIONS.md)."},
	"mail.exists.not_you":      {"Was jij dit niet? Dan hoef je niets te doen. Je account blijft zoals het is.", "Wasn't this you? Then you don't need to do anything. Your account stays as it is."},

	// A message from the question form on the homepage, to the site's own
	// address. Only the Dutch texts are used: we read these ourselves.
	"mail.contact.subject": {"Bericht via de site van %s", "Message via the site from %s"},
	"mail.contact.intro":   {"Iemand stuurde een bericht via Nog vragen? op de homepage.", "Someone sent a message through Nog vragen? on the homepage."},
	"mail.contact.from":    {"Van: %s. Beantwoorden gaat naar dit adres.", "From: %s. Replying goes to this address."},
	"mail.contact.lang":    {"Geschreven op de site in het %s.", "Written on the site in %s."},
	"mail.contact.lang_nl": {"Nederlands", "Dutch"},
	"mail.contact.lang_en": {"Engels", "English"},

	// While email is switched off (MAIL_ENABLED=false): what needs an email
	// is refused with this.
	"mail.budget": {"Er gaan nu te veel e-mails uit. Probeer het over een uur opnieuw.", "Too many emails are going out right now. Try again in an hour."},
	"mail.off":    {"E-mail staat nog uit, dus we kunnen nu geen mail sturen.", "Email is still switched off, so we can't send email right now."},
})

package i18n

// Texts of the Koopregels (config.BuyRules, config.BuyerAccount): why rules
// can't be saved.
var _ = register(map[string][2]string{
	"buy.invalid":             {"Deze koopregels kloppen niet.", "These buying rules are not valid."},
	"buy.version":             {"Deze koopregels zijn van een andere versie. Laad de pagina opnieuw.", "These buying rules are from another version. Reload the page."},
	"buy.mode":                {"Kies uit, alles vragen of automatisch.", "Choose off, ask me everything or automatic."},
	"buy.opening":             {"Kies een openingsbod: een percentage, Lowball, Goede deal of Eerlijke prijs.", "Choose an opening bid: a percentage, Lowball, Good deal or Fair price."},
	"buy.opening_percent":     {"Het openingsbod is 30 tot 100%% van de vraagprijs.", "The opening bid is 30–100%% of the asking price."},
	"buy.max_price":           {"De hoogste prijs is een bedrag tot € 100.000.", "The most it may pay is an amount up to €100,000."},
	"buy.step":                {"Bieden gaat in stappen van € 1 tot € 1000.", "Bids go up in steps of €1 to €1000."},
	"buy.bid_max":             {"Het hoogste bod op een biedadvertentie is een bedrag tot de hoogste prijs.", "The most it bids on a bid listing is an amount up to the most it may pay."},
	"buy.pickup_km":           {"Ophalen kan 1 tot 300 km ver.", "Pickup can be 1–300 km away."},
	"buy.shipping_cost":       {"Verzendkosten zijn hoogstens € 1000.", "Shipping costs at most €1000."},
	"buy.pay_needs_shipping":  {"Betalen zonder ja kan alleen met verzenden aan.", "Paying without a yes needs shipping on."},
	"buy.pay_needs_cap":       {"Betalen zonder ja kan alleen met een bestedingslimiet per dag of per week.", "Paying without a yes needs a spend cap per day or per week."},
	"buy.cap_in_use":          {"Deze producten betalen zonder ja, dus de bestedingslimiet blijft nodig: %s.", "These products pay without a yes, so the spend cap is still needed: %s."},
	"buy.scam":                {"Kies vanaf mogelijk, waarschijnlijk of een percentage van 1 tot 100.", "Choose from possible, likely or a percentage from 1 to 100."},
	"buy.max_open":            {"Er kunnen 1 tot 10 onderhandelingen tegelijk lopen.", "1–10 negotiations can be open at once."},
	"buy.text":                {"Tekst mag geen regeleinden of andere stuurtekens bevatten.", "Text can't contain line breaks or other control characters."},
	"buy.tone":                {"De toon is hoogstens %d tekens.", "The tone is at most %d characters."},
	"buy.auto_needs_max":      {"Automatisch kan alleen met een hoogste prijs.", "Automatic needs the most it may pay."},
	"buy.auto_needs_delivery": {"Automatisch kan alleen met ophalen of verzenden aan.", "Automatic needs pickup or shipping on."},
	"buy.first_name":          {"De voornaam is hoogstens %d tekens.", "The first name is at most %d characters."},
	"buy.phone":               {"Vul een Nederlands telefoonnummer in, zoals 06 12345678.", "Enter a Dutch phone number, such as 06 12345678."},
	"buy.street":              {"Vul je straat en huisnummer in, zoals Dam 12, hoogstens %d tekens.", "Enter your street and house number, such as Dam 12, at most %d characters."},
	"buy.postcode":            {"Vul een postcode in, zoals 1012 JS.", "Enter a postcode, such as 1012 JS."},
	"buy.pickup_times":        {"Er zijn hoogstens %d ophaaltijden.", "There are at most %d pickup times."},
	"buy.pickup_time":         {"Een ophaaltijd is een dag met een begin en een eind, zoals ma 18:00–21:00.", "A pickup time is a day with a start and an end, such as Mon 18:00–21:00."},
	"buy.spend_cap":           {"Een bestedingslimiet is een bedrag tot € 100.000, per week niet lager dan per dag.", "A spend cap is an amount up to €100,000, per week no lower than per day."},
	"buy.conflict":            {"Deze koopregels zijn net ergens anders opgeslagen. Bekijk ze opnieuw.", "These buying rules were just saved somewhere else. Look at them again."},
})

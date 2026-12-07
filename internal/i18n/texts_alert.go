package i18n

// Texts of the Telegram alert (internal/notify/alert_format.go,
// internal/monitor/sender.go and the test alert in scam_demo.go). The AI's own
// summary, reasons and odd details stay English; only their headings are here.
var _ = register(map[string][2]string{
	"alert.level.likely":   {"Verdacht", "Likely scam"},
	"alert.level.possible": {"Twijfelachtig", "Possible scam"},
	"alert.level.none":     {"Lijkt normaal", "Looks normal"},
	"alert.source.ai":      {"AI", "AI"},
	"alert.source.rules":   {"alleen regels", "rules only"},

	// %s is the amount, in bold.
	"alert.price.asking":    {"%s vraagprijs", "%s asking price"},
	"alert.price.bids_from": {"Bieden vanaf %s", "Bids from %s"},
	"alert.price.similar":   {"vergelijkbaar ~%s", "similar ads ~%s"},

	"alert.heading.ai":     {"Volgens de AI", "The AI says"},
	"alert.heading.odd":    {"Opvallende details", "Odd details"},
	"alert.heading.seller": {"Verkoper", "Seller"},
	"alert.seller.unknown": {"nog niet gecheckt", "not checked yet"},
	"alert.ai_written":     {"Beschrijving lijkt door AI geschreven", "Description looks AI-written"},
	"alert.warning":        {"Betaal nooit buiten Marktplaats of via een link die de verkoper stuurt.", "Never pay outside Marktplaats or through a link the seller sends."},
	"alert.open":           {"Open op Marktplaats", "Open on Marktplaats"},
	"alert.ai_bid":         {"Laat de AI bieden", "Let the AI bid"},
	"alert.view":           {"Bekijk op Marktplaats", "View on Marktplaats"},

	// The seller line, as on the deal list.
	"alert.seller.business":      {"zakelijke verkoper", "business seller"},
	"alert.seller.new":           {"account jonger dan 1 jaar", "account under 1 year old"},
	"alert.seller.years.one":     {"%d jaar op Marktplaats", "%d year on Marktplaats"},
	"alert.seller.years.other":   {"%d jaar op Marktplaats", "%d years on Marktplaats"},
	"alert.seller.no_reviews":    {"geen reviews", "no reviews"},
	"alert.seller.reviews.one":   {"%d review (%s/5)", "%d review (%s/5)"},
	"alert.seller.reviews.other": {"%d reviews (%s/5)", "%d reviews (%s/5)"},
	"alert.seller.verified":      {"%s geverifieerd", "%s verified"},
	"alert.seller.not_verified":  {"niet geverifieerd", "not verified"},
	"alert.verified.bank":        {"bank", "bank"},
	"alert.verified.phone":       {"telefoon", "phone"},
	"alert.verified.ID":          {"ID", "ID"},

	// Why the alert was sent (sender.go).
	"alert.reason.new":         {"Nieuwe advertentie", "New listing"},
	"alert.reason.drop":        {"Prijs gezakt", "Price dropped"},
	"alert.reason.target":      {"Onder je maximumprijs gezakt", "Dropped below your max price"},
	"alert.reason.at_or_below": {"Op of onder je %s", "At or below your %s"},
	"alert.fact.model":         {"Model: %s", "Model: %s"},
	"alert.fact.mentions":      {"Verkoper noemt: %s", "Seller mentions: %s"},
	"alert.fact.check":         {"Let op: %s", "Check: %s"},
	"alert.fact.unspecified":   {"niet genoemd", "Not specified"},
	"alert.caveat":             {"Alleen de vraagprijs: verzending, kosten en staat zijn niet gecheckt.", "Asking price only: shipping, fees and condition aren't checked."},

	// The test alert (scam_demo.go).
	"alert.test.label":          {"🧪 Testmelding", "🧪 Test alert"},
	"alert.test.made_up":        {"Dit is een verzonnen advertentie om de scamcheck te laten zien.", "This is a made-up listing to show the scam check."},
	"alert.test.ai_failed":      {"AI-check mislukt: %s", "AI check failed: %s"},
	"alert.test.key_unreadable": {"De AI-scamcheck kan de opgeslagen API-sleutel niet openen, dus je ziet alleen de score van de regels. Plak de sleutel opnieuw.", "The AI scam check can't open the saved API key, so this shows the rule score only. Paste the key again."},
	"alert.test.ai_slow":        {"De AI deed er te lang over, dus je ziet alleen de score van de regels. Echte meldingen wachten langer op de AI.", "The AI took too long, so this shows the rule score only. Real alerts wait longer for the AI."},
	"alert.test.no_ai":          {"De AI-scamcheck heeft geen API-sleutel, dus je ziet alleen de score van de regels.", "The AI scam check has no API key, so this shows the rule score only."},
})

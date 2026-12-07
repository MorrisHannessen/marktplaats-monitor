package i18n

// Texts of the scrapers (internal/marktplaats, internal/scraper): why a
// search failed or the scrapers stopped. They are kept in Postgres as notes
// (store.NoteOf) and shown later, so their values are text: use %v. Most
// are shown after "Zoeken is gestopt: " and similar, so they start in lower
// case and have no full stop.
var _ = register(map[string][2]string{
	"marktplaats.network_failed":       {"netwerkverzoek mislukt of duurde te lang", "network request failed or timed out"},
	"marktplaats.response_interrupted": {"antwoord onderbroken", "response interrupted"},
	"marktplaats.http_delayed":         {"HTTP %v; verzoek uitgesteld", "HTTP %v; request delayed"},
	"marktplaats.http_stopped":         {"HTTP %v; verzoek gestopt, niets omzeild", "HTTP %v; request stopped, no bypass attempted"},
	"marktplaats.unexpected_response":  {"onverwachte grootte of soort antwoord; misschien een toegangscontrole", "unexpected response size or type; possibly an access challenge"},
	"marktplaats.unexpected_json":      {"onverwachte JSON in het antwoord", "unexpected JSON response structure"},
	"marktplaats.search_changed":       {"zoekantwoord veranderd of met ongeldige advertenties", "search response changed or contained invalid listings"},
	"marktplaats.proxy_auth_refused":   {"de proxy van de scraper weigerde zijn gebruikersnaam of wachtwoord (HTTP %v)", "the scraper's proxy refused its user name or password (HTTP %v)"},
	"marktplaats.proxy_refused":        {"de proxy van de scraper weigerde het verzoek (HTTP %v)", "the scraper's proxy refused the request (HTTP %v)"},
	"marktplaats.proxy_failed":         {"verzoek via de proxy van de scraper mislukt of duurde te lang", "request through the scraper's proxy failed or timed out"},
	"marktplaats.photo_failed":         {"foto ophalen mislukt", "photo request failed"},
	"marktplaats.listing_page_failed":  {"advertentiepagina ophalen mislukt", "listing page request failed"},

	"scraper.none_running": {"er draait geen scraper; start de scraperdienst", "no scraper is running; start the scraper service"},

	// A price check that failed, as the price checker shows it.
	"scraper.price_check_failed":     {"Zoeken op Marktplaats is mislukt. Bekijk de status van het zoeken en probeer het later opnieuw.", "Marktplaats search failed. Check the source status and try again later."},
	"scraper.price_check_stopped":    {"De scraper stopte voordat het zoeken klaar was. Probeer het opnieuw.", "The scraper stopped before the search finished. Try again."},
	"scraper.price_check_no_scraper": {"Er was geen scraper vrij om op Marktplaats te zoeken. Probeer het later opnieuw.", "No scraper was free to search Marktplaats. Try again later."},
})

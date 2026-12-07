package i18n

// Texts of internal/web: the page shell and the errors of its routes.
var _ = register(map[string][2]string{
	// The page shell (index.html).
	"shell.title":   {"Marktplaats Monitor", "Marktplaats Monitor"},
	"shell.loading": {"Marktplaats Monitor laden…", "Loading Marktplaats Monitor…"},
	// The AI-agents page (agents_page.go).
	"shell.agents_title":       {"AI-agents · Marktplaats Monitor", "AI agents · Marktplaats Monitor"},
	"shell.agents_description": {"Laat je AI-agent Marktplaats in de gaten houden: hij maakt je account, volgt je product en meldt je de deal, met een scamcheck.", "Let your AI agent watch Marktplaats: it makes your account, follows your product and tells you about the deal, with a scam check."},
	"shell.noscript":           {"Marktplaats Monitor werkt alleen met JavaScript aan.", "Marktplaats Monitor needs JavaScript."},

	"web.page_outdated":    {"Deze pagina is verouderd. Laad hem opnieuw en probeer het nog eens.", "This page is out of date. Reload it and try again."},
	"web.language_invalid": {"Kies Nederlands of Engels.", "Choose Dutch or English."},
	"track.empty":          {"Typ het product dat je zoekt, bijvoorbeeld “Mac mini M4 onder €400”.", "Type the product you're looking for, for example “Mac mini M4 under €400”."},
	"track.too_long":       {"Gebruik maximaal 100 tekens voor de productnaam.", "Use at most 100 characters for the product name."},
	"web.something_wrong":  {"Er ging iets mis. Probeer het opnieuw.", "Something went wrong. Try again."},
	"web.too_many_reads":   {"Even rustig aan: probeer het over een minuut opnieuw.", "Slow down a little: try again in a minute."},
	"web.not_found":        {"Dit bestaat niet.", "Not found."},
	"shell.not_found":      {"Pagina niet gevonden · Marktplaats Monitor", "Page not found · Marktplaats Monitor"},
})

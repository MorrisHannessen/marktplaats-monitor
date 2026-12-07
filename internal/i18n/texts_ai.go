package i18n

// Texts of internal/ai: why the AI checks are paused. They're kept in
// app_state as notes, and the AI card shows them.
var _ = register(map[string][2]string{
	"ai.budget_used": {"het dagbudget is op", "the daily budget is used up"},
	"ai.spend_limit": {"de limiet of het tegoed bij OpenAI is op", "the limit or credit at OpenAI is used up"},
	"ai.bad_key":     {"OpenAI weigert de API-sleutel, of het model", "OpenAI refuses the API key, or the model"},
	"ai.paused":      {"de AI-checks staan op pauze; de reden staat op de AI-kaart onder Koppelingen", "AI checks are paused; the AI card under Connections says why"},
	"ai.no_price":    {"geen prijs bekend voor %s in AI_PRICES", "no price known for %s in AI_PRICES"},
})

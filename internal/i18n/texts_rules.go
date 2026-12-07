package i18n

// Texts of the deal rules (config.DealRules): why an admin's rules can't be saved.
var _ = register(map[string][2]string{
	"rules.invalid":         {"Deze dealregels kloppen niet.", "These deal rules are not valid."},
	"rules.compare":         {"Vergelijk op precies of op model.", "Compare on exact or on model."},
	"rules.fake_price":      {"Een nepprijs is een heel bedrag tussen € 0 en € 1000.", "A fake price is a whole amount between €0 and €1000."},
	"rules.min_comparables": {"Minimaal vergelijkbaar moet tussen 2 en 50 liggen.", "The minimum to compare must be 2–50."},
	"rules.good_deal":       {"Een goede deal ligt 1 tot 60%% onder de markt.", "A good deal is 1–60%% under the market."},
	"rules.too_good":        {"Te mooi om waar te zijn moet onder de goede deal liggen.", "Too good to be true must be below a good deal."},
	"rules.fresh":           {"Nog te koop moet tussen 5 minuten en 24 uur liggen.", "Still for sale must be 5 minutes to 24 hours."},
	"rules.chance_days":     {"Al te koop moet tussen 1 en 90 dagen liggen.", "On sale for must be 1–90 days."},
	"rules.chance_offer":    {"Het bod ligt 1 tot 50%% onder de vraagprijs en nooit onder 30%% ervan.", "The offer is 1–50%% under the asking price and never under 30%% of it."},
	"rules.too_many_words":  {"Een lijst heeft hoogstens %d woorden.", "A list has at most %d words."},
	"rules.word":            {"\"%s\" kan geen woord in een lijst zijn: gebruik letters, cijfers en spaties, tot 60 tekens.", "\"%s\" can't be a word in a list: use letters, digits and spaces, up to 60 characters."},
	"rules.conflict":        {"Iemand anders heeft de dealregels net opgeslagen. Bekijk ze opnieuw.", "Someone else just saved the deal rules. Look at them again."},
	"rules.no_product":      {"Dit product bestaat niet meer.", "This product no longer exists."},
})

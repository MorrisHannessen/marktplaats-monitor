package deals

import (
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/marktplaats"
)

// The default word lists match what the hard-coded patterns before the deal
// rules matched (3bc03e9^), on the kind of text listings have.
func TestDefaultWordListsMatchTheOldPatterns(t *testing.T) {
	r := config.DefaultDealRules()
	old := map[string]func(title, text string) bool{
		"wanted": func(title, text string) bool {
			return marktplaats.HasPattern(title, `\b(gezocht|wanted|inkoop|gezoch[t]?|we buy)\b`) || marktplaats.HasPattern(text, `\b(ik zoek|wij zoeken|ik koop uw|op zoek naar)\b`)
		},
		"damage": func(_, text string) bool {
			return marktplaats.HasPattern(notDamaged(text), `\b(defect(e|en)?|kapot(te)?|broken|faulty|untested|ongetest|reparatie|repair|onderdelen|parts only|werkt niet|niet werkend|gaat niet aan|start niet|banned|geban(ned|d)|hdmi poort kapot)\b`)
		},
		"rental": func(_, text string) bool {
			return marktplaats.HasPattern(text, `\b(per maand|per month|maandbedrag|huur|huren|rental|aanbetaling|deposit)\b`)
		},
	}
	now := map[string]func(title, text string) bool{
		"wanted": func(title, text string) bool { return hasWords(title, r.Wanted) || hasWords(text, r.WantedText) },
		"damage": func(_, text string) bool { return hasWords(notDamaged(text), r.Damage) },
		"rental": func(_, text string) bool { return hasWords(text, r.Rental) },
	}
	titles := []string{"ps5 gezocht", "gezocht: ps5", "wanted ps5", "inkoop consoles", "we buy ps5", "ps5 slim", "ps5 (gezocht)", "ps5 kapot", "ps5-defect", "ps5 te huur", "huurkoop ps5", "ps5 defecten lot"}
	bodies := []string{"", "ik zoek een ps5", "op zoek naar games", "werkt niet meer", "geen defect, werkt prima", "niet kapot", "kapotte hdmi poort", "voor onderdelen", "€20 per maand", "aanbetaling mag", "gebannd account", "huren kan ook", "we buy and sell", "ongetest", "defecte controller", "Niet werkend.", "start niet op"}
	for _, title := range titles {
		for _, body := range bodies {
			title, text := marktplaats.ListingText(title), marktplaats.ListingText(title+" "+body)
			for list, before := range old {
				if before(title, text) != now[list](title, text) {
					t.Errorf("%s on %q / %q: before %v, now %v", list, title, body, before(title, text), now[list](title, text))
				}
			}
		}
	}
}

// A kind an admin switches off no longer leaves a console's listing out.
func TestAccessoryKindOffOnAConsole(t *testing.T) {
	search := config.DefaultConfig().Search
	pad := dealProduct("m1", 6000)
	pad.Title = "PS5 DualSense controller wit"
	if f := classify(pad, search, classifyOptions{rules: config.DefaultDealRules()}); !f.ProductMismatch {
		t.Fatal("a controller is not a PS5 by default")
	}
	r := config.DefaultDealRules()
	r.AccessoriesOff = []string{"controllers"}
	if f := classify(pad, search, classifyOptions{rules: r}); f.ProductMismatch {
		t.Fatalf("controllers switched off still leave it out: %v", f.Warnings)
	}
	game := dealProduct("m2", 6000)
	game.Title = "GTA 6 PS5"
	r.AccessoriesOff = []string{"games"}
	if f := classify(game, search, classifyOptions{rules: r}); !f.ProductMismatch {
		t.Fatal("a game title is still no console")
	}
}

// A trial credits the kind that left a listing out, not the first one named
// somewhere in it.
func TestTrialCreditsTheKindThatLeftItOut(t *testing.T) {
	now := time.Now()
	c := dealConfig()
	c.Search.Query = "iphone 12"
	sleeve := marktplaats.Product{ID: "m1", Title: "iPhone 12 hoesje", Description: "Met 2 games erbij", PriceCents: ptr(int64(1500)), PriceType: "FIXED"}
	own := marktplaats.Product{ID: "m2", Title: "iPhone 12 étui", Description: "Mooi étui", PriceCents: ptr(int64(1500)), PriceType: "FIXED"}
	r := config.DefaultDealRules()
	r.AccessoryWords = []string{"étui"}
	trial := TryRules([]Deal{{Product: sleeve, FirstSeenMS: now.UnixMilli()}, {Product: own, FirstSeenMS: now.UnixMilli()}}, c, r, now)
	if trial.Kinds["cases"] != 1 || trial.Kinds["games"] != 0 || trial.Words["accessory_words"]["étui"] != 1 || trial.Effects["accessories"] != 2 {
		t.Fatalf("credited: kinds %v, words %v", trial.Kinds, trial.Words["accessory_words"])
	}
}

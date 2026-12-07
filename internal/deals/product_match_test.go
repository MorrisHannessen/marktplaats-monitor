package deals

import "testing"

func TestDealsRequireTheRequestedProduct(t *testing.T) {
	for _, tc := range []struct {
		query, title, description string
		want                      bool
	}{
		// Real false positives: no generic "game" keyword in the title.
		{"ps5", "Horizon Forbidden West Complete Edition (geseald)Diverse PS5", "De game is nieuw en geseald.", false},
		{"ps5", "Assassin's Creed Black Flag Resynced PS5 / CD Krasvrij", "Dit avontuurlijke spel biedt verbeterde graphics.", false},
		{"ps5", "Ghost of Tsushima Director's Cut PS5 CD Krasvrij/Diverse PS5", "De game is in uitstekende staat.", false},
		{"ps5", "PS5 Mystery Adventure", "", false},
		{"ps4", "Red Dead Redemption 2 PS4", "", false},
		{"xbox series x", "Forza Horizon 5 Xbox Series X", "", false},
		{"nintendo switch", "Zelda Tears of the Kingdom Nintendo Switch", "", false},
		{"ps5", "PS5 Slim Disc 1TB", "", true},
		{"ps5", "PlayStation 5", "", true},
		{"ps5", "Gloednieuwe playstation 5 slim digital edition", "", true},
		{"ps5", "PS5 Pro 2TB Boxed", "", true},
		{"ps5", "PS5 nieuw in doos", "", true},
		{"ps5", "PS5 Slim Disc + 2 controllers + 3 games", "", true},
		{"ps5", "PS5 Slim met Horizon Forbidden West", "", true},
		{"ps5", "PS5 console Spider-Man edition", "", true},
		{"ps5", "PS5 Slim en 2 controllers", "", true},
		{"switch", "Switch met Mario Kart", "", true},
		{"ps5", "PS5 Slim", "De console wordt niet meegeleverd.", false},
		{"ps5", "PS5", "Dit is alleen de game, zonder console.", false},
		{"ps5", "PS5", "Ik verkoop alleen de game.", false},
		{"ps5", "PS5 controller", "Geschikt voor PS5 Slim Disc 1TB.", false},
		{"ps5", "PS5-hoesje", "", false},
		{"ps5", "PS5 accessoires", "", false},
		{"ps5", "Skin compatible with PS5", "", false},
		{"iphone 15", "iPhone 15 128GB", "", true},
		{"iphone 15", "iPhone 15 met hoesje en oplader", "", true},
		{"iphone 15", "iPhone 15 hoesje", "", false},
		{"iphone 15", "Screenprotector voor iPhone 15", "", false},
		{"iphone 15", "iPhone 15 batterij", "", false},
		{"iphone 15", "iPhone 15", "Alleen de doos. iPhone 15 niet inbegrepen.", false},
		{"iphone 15", "iPhone 15", "Dit is alleen de hoes.", false},
		{"iphone 15", "iPhone 15 Pro", "Verkoop zonder oplader.", true},
		{"iphone 15", "Samsung Galaxy", "Alternatief voor iPhone 15.", false},
		{"iphone 15", "iPhone 150 hoes", "", false},
		{"steam deck", "Steam Deck OLED 512GB", "", true},
		{"steam deck", "Steam Deck dock", "", false},
		{"macbook air", "MacBook Air M2 met oplader", "", true},
		{"macbook air", "MacBook Air toetsenbord", "", false},
		{"canon r5", "Canon R5 body met lens", "", true},
		{"canon r5", "Canon R5 lens", "", false},
		{"dyson v15", "Dyson V15 stofzuiger", "", true},
		{"dyson v15", "Dyson V15 filter", "", false},
		{"gazelle fiets", "Gazelle fiets met fietstas", "", true},
		{"gazelle fiets", "Accu voor Gazelle fiets", "", false},
		{"lego 10316", "LEGO 10316 Rivendell compleet", "", true},
		{"lego 10316", "LEGO 10316 handleiding", "", false},
		{"network switch", "Network switch 8 ports", "", true},
		{"bang and olufsen h95", "Bang and Olufsen H95 met doos", "", true},
		{"bang & olufsen h95", "Bang & Olufsen H95 + doos", "", true},
		// Accessory and game watches are valid; accessories *for* those are not.
		{"ps5 controller", "PS5 controller met kabel", "", true},
		{"ps5 controller", "PS5 controller hoes", "", false},
		{"ps5 games", "PS5 games collectie", "", true},
		{"horizon forbidden west", "Horizon Forbidden West PS5", "", true},
		{"iphone 15 hoesje", "iPhone 15 hoesje", "", true},
		{"steam deck dock", "Steam Deck dock", "", true},
		{"canon lens", "Canon lens 50mm", "", true},
		{"dyson filter", "Dyson filter", "", true},
	} {
		t.Run(tc.query+"/"+tc.title+"/"+tc.description, func(t *testing.T) {
			c := dealConfig()
			c.Search.Query = tc.query
			p := dealProduct("m1", 12000)
			p.Title, p.Description = tc.title, tc.description
			f := classifyDeal(p, c.Search)
			if f.Eligible != tc.want || f.ProductMismatch == tc.want {
				t.Fatalf("eligible=%v mismatch=%v warnings=%v", f.Eligible, f.ProductMismatch, f.Warnings)
			}
			if AlertMatches(c, p) != tc.want {
				t.Fatal("target alerts disagree with product matching")
			}
		})
	}
}

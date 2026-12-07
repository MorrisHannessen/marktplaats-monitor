package notify

import (
	"strings"
	"testing"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/scam"
)

// escapingCheck is a likely scam whose every value needs escaping.
func escapingCheck() (marktplaats.Product, scam.ScamCheck) {
	years, reviews := 0, 0
	p := scamProduct("x")
	p.Title, p.City, p.URL = `Mac <mini> & "M4"`, "Vaals", "https://www.marktplaats.nl/v/m1?a=1&b=2"
	check := scam.ScamCheck{Level: "likely", Percent: 91, Source: "ai", Reasons: []string{"long rule text"},
		Flags: []string{"only ships, no pickup", "wants <Tikkie>", "a", "b", "c", "d", "cut"}, Where: []string{"far, on the edge of the country"},
		Seller: scam.ScamSeller{Name: "Jan", Checked: true, ActiveYears: &years, Reviews: &reviews, Verified: []string{}},
		AI:     &scam.AICheck{Summary: "Fake <b>listing</b>.", Reasons: []string{"reused photo", " "}, OddDetails: []string{"courier insurance"}}}
	return p, check
}

func TestAlertHTMLEscapesAndFoldsDetails(t *testing.T) {
	p, check := escapingCheck()
	median := int64(65000)
	got := AlertHTML(i18n.EN, "mac & mini", "New listing", p, &median, []string{"Model: M4 · 16GB"}, check)
	want := "<b>Mac &lt;mini&gt; &amp; &#34;M4&#34;</b>\n💶 <b>€300</b> asking price · similar ads ~€650\n" +
		"🔴 <b>Likely scam · 91%</b> · <i>AI</i>\n📍 Vaals · far, on the edge of the country\n" +
		"• only ships, no pickup\n• wants &lt;Tikkie&gt;\n• a\n• b\n• c\n• d\n" +
		"<blockquote>🤖 Fake &lt;b&gt;listing&lt;/b&gt;.</blockquote>\n" +
		"<blockquote expandable><b>The AI says</b>\n• reused photo\n\n<b>Odd details</b>\n• courier insurance\n\n<b>Seller</b>\nJan · account under 1 year old · no reviews · not verified</blockquote>\n" +
		"⚠️ Never pay outside Marktplaats or through a link the seller sends.\n\n" +
		"<i>New listing · mac &amp; mini</i>\nModel: M4 · 16GB\n" +
		`<a href="https://www.marktplaats.nl/v/m1?a=1&amp;b=2">Open on Marktplaats</a>`
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	bid := p
	bid.PriceType, bid.PriceCents = "MIN_BID", ptr(int64(12550))
	if got := priceHTML(i18n.EN, bid); got != "💶 Bids from <b>€125.50</b>" {
		t.Fatal(got)
	}
}

// A Dutch alert has the same structure, Dutch headings and a decimal comma;
// the AI's own text stays as it is, and every value is still escaped.
func TestAlertHTMLInDutch(t *testing.T) {
	p, check := escapingCheck()
	p.PriceCents = ptr(int64(26550))
	median := int64(31025)
	got := AlertHTML(i18n.NL, "mac & mini", "Op of onder je €300", p, &median, []string{"Verkoper noemt: <2> controllers"}, check)
	want := "<b>Mac &lt;mini&gt; &amp; &#34;M4&#34;</b>\n💶 <b>€265,50</b> vraagprijs · vergelijkbaar ~€310,25\n" +
		"🔴 <b>Verdacht · 91%</b> · <i>AI</i>\n📍 Vaals · far, on the edge of the country\n" +
		"• only ships, no pickup\n• wants &lt;Tikkie&gt;\n• a\n• b\n• c\n• d\n" +
		"<blockquote>🤖 Fake &lt;b&gt;listing&lt;/b&gt;.</blockquote>\n" +
		"<blockquote expandable><b>Volgens de AI</b>\n• reused photo\n\n<b>Opvallende details</b>\n• courier insurance\n\n<b>Verkoper</b>\nJan · account jonger dan 1 jaar · geen reviews · niet geverifieerd</blockquote>\n" +
		"⚠️ Betaal nooit buiten Marktplaats of via een link die de verkoper stuurt.\n\n" +
		"<i>Op of onder je €300 · mac &amp; mini</i>\nVerkoper noemt: &lt;2&gt; controllers\n" +
		`<a href="https://www.marktplaats.nl/v/m1?a=1&amp;b=2">Open op Marktplaats</a>`
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	bid := p
	bid.PriceType, bid.PriceCents = "MIN_BID", ptr(int64(12550))
	if got := priceHTML(i18n.NL, bid); got != "💶 Bieden vanaf <b>€125,50</b>" {
		t.Fatal(got)
	}
	years, reviews := 3, 12
	seller := scam.ScamSeller{Name: "Jan", Business: true, Checked: true, ActiveYears: &years, Reviews: &reviews, Rating: 4.8, Verified: []string{"bank", "phone"}}
	if got := sellerLine(i18n.NL, seller); got != "Jan · zakelijke verkoper · 3 jaar op Marktplaats · 12 reviews (4,8/5) · bank, telefoon geverifieerd" {
		t.Fatal(got)
	}
	if got := sellerLine(i18n.EN, seller); got != "Jan · business seller · 3 years on Marktplaats · 12 reviews (4.8/5) · bank, phone verified" {
		t.Fatal(got)
	}
	years, reviews = 1, 1
	if got := sellerLine(i18n.EN, seller); got != "Jan · business seller · 1 year on Marktplaats · 1 review (4.8/5) · bank, phone verified" {
		t.Fatal(got)
	}
	plain := AlertHTML(i18n.NL, "q", "Nieuwe advertentie", scamProduct("Werkt prima"), nil, nil, scam.AssessScam(scamProduct("Werkt prima"), nil, nil, nil, nil, i18n.NL))
	if !strings.HasPrefix(plain, "<b>PS5 Slim Disc 1TB</b>\n💶 <b>€300</b> vraagprijs\n🟢 <b>Lijkt normaal · 0%</b> · <i>alleen regels</i>\n📍 Utrecht\n<blockquote expandable><b>Verkoper</b>\nnog niet gecheckt</blockquote>\n") || strings.Contains(plain, "Betaal nooit") {
		t.Fatal(plain)
	}
}

func scamProduct(description string) marktplaats.Product {
	p := dealProduct("m1", 30000)
	p.Description = description
	p.Seller = marktplaats.Seller{ID: 7, Name: "Jan"}
	p.Delivery = "Ophalen of Verzenden"
	return p
}

func TestScamSignals(t *testing.T) {
	zero, years := 0, 9
	trusted := &marktplaats.SellerCheck{BankVerified: true, PhoneVerified: true, IDVerified: true, Reviews: 40, Rating: 4.8}
	unverified := &marktplaats.SellerCheck{}
	median := int64(40000)
	for _, tc := range []struct {
		name    string
		product func(marktplaats.Product) marktplaats.Product
		listing *marktplaats.ListingCheck
		seller  *marktplaats.SellerCheck
		median  *int64
		level   string
		reason  string
	}{
		{name: "ordinary listing", listing: &marktplaats.ListingCheck{ActiveYears: &years, Images: 6}, seller: trusted, median: &median, level: "none"},
		{name: "phone number alone", product: func(p marktplaats.Product) marktplaats.Product { p.Description = "Bel 06-12345678"; return p }, level: "none", reason: "phone number"},
		{name: "whatsapp and payment link", product: func(p marktplaats.Product) marktplaats.Product {
			p.Description = "Stuur een appje, betalen via Tikkie"
			return p
		}, level: "possible", reason: "WhatsApp"},
		{name: "foreign number", product: func(p marktplaats.Product) marktplaats.Product { p.Description = "WhatsApp +44 7911 123456"; return p }, level: "possible", reason: "foreign phone"},
		{name: "abroad courier", product: func(p marktplaats.Product) marktplaats.Product {
			p.Description = "Ik werk in het buitenland, verzending alleen via koerier"
			p.Abroad = true
			return p
		}, level: "likely", reason: "outside the Netherlands"},
		{name: "new unverified account shipping only", product: func(p marktplaats.Product) marktplaats.Product { p.Delivery = "Verzenden"; return p },
			listing: &marktplaats.ListingCheck{ActiveYears: &zero, Images: 1}, seller: unverified, level: "likely", reason: "no bank, phone or ID"},
		{name: "far below market", product: func(p marktplaats.Product) marktplaats.Product { p.PriceCents = ptr(int64(12000)); return p }, median: &median, level: "possible", reason: "less than 40%"},
		{name: "business website link", product: func(p marktplaats.Product) marktplaats.Product {
			p.Description = "Bekijk www.shop.nl of mail info@shop.nl"
			p.Seller.Business = true
			return p
		}, level: "none"},
		{name: "full description from listing page", listing: &marktplaats.ListingCheck{Description: "Betaal eerst via betaalverzoek, NL91ABNA0417164300"}, level: "likely", reason: "IBAN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := scamProduct("Werkt prima, ophalen in Utrecht")
			if tc.product != nil {
				p = tc.product(p)
			}
			got := scam.AssessScam(p, tc.listing, tc.seller, nil, tc.median, i18n.EN)
			if got.Level != tc.level || tc.reason != "" && !strings.Contains(strings.Join(got.Reasons, "; "), tc.reason) {
				t.Fatalf("%+v", got)
			}
			if strings.Contains(AlertHTML(i18n.EN, "q", "New", p, nil, nil, got), "Never pay outside Marktplaats") != (tc.level != "none") {
				t.Fatal("warning does not match level")
			}
			nl := scam.AssessScam(p, tc.listing, tc.seller, nil, tc.median, i18n.NL)
			if nl.Score != got.Score || strings.Contains(AlertHTML(i18n.NL, "q", "Nieuw", p, nil, nil, nl), "Betaal nooit buiten Marktplaats") != (tc.level != "none") {
				t.Fatal("Dutch alert scores or warns differently")
			}
		})
	}
}

func TestAIVerdictSetsScamRisk(t *testing.T) {
	p := scamProduct("Stuur een appje, betalen via Tikkie")
	ai := &scam.AICheck{Percent: 12, Verdict: "looks_normal", Summary: "Long-standing seller with own photos.", Reasons: []string{"pickup offered"}, AIWritten: true, OddDetails: []string{}}
	got := scam.AssessScam(p, nil, nil, ai, nil, i18n.EN)
	if got.Source != "ai" || got.Percent != 12 || got.Level != "none" || got.Score == 0 {
		t.Fatalf("%+v", got)
	}
	lines := AlertHTML(i18n.EN, "q", "New", p, nil, nil, got)
	for _, want := range []string{"\n🟢 <b>Looks normal · 12%</b> · <i>AI</i>\n📍 Utrecht\n• wants Tikkie or a payment link\n", "<blockquote>🤖 Long-standing seller with own photos.</blockquote>\n", "<b>The AI says</b>\n• pickup offered\n", "<b>Odd details</b>\n• Description looks AI-written\n"} {
		if !strings.Contains(lines, want) {
			t.Fatalf("%q missing %q", lines, want)
		}
	}
	if strings.Contains(lines, "Never pay outside Marktplaats") {
		t.Fatal("normal listing got a payment warning")
	}
	nl := AlertHTML(i18n.NL, "q", "Nieuw", p, nil, nil, scam.AssessScam(p, nil, nil, ai, nil, i18n.NL))
	for _, want := range []string{"\n🟢 <b>Lijkt normaal · 12%</b> · <i>AI</i>\n📍 Utrecht\n• wil een Tikkie of betaallink\n", "<blockquote>🤖 Long-standing seller with own photos.</blockquote>\n", "<b>Volgens de AI</b>\n• pickup offered\n", "<b>Opvallende details</b>\n• Beschrijving lijkt door AI geschreven\n"} {
		if !strings.Contains(nl, want) {
			t.Fatalf("%q missing %q", nl, want)
		}
	}
	ai.Percent = 85
	if got := scam.AssessScam(p, nil, nil, ai, nil, i18n.EN); got.Level != "likely" || !strings.Contains(AlertHTML(i18n.EN, "q", "New", p, nil, nil, got), "\n🔴 <b>Likely scam · 85%</b> · <i>AI</i>\n") {
		t.Fatalf("%+v", got)
	}
	plain := AlertHTML(i18n.EN, "q", "New", scamProduct("Werkt prima"), nil, nil, scam.AssessScam(scamProduct("Werkt prima"), nil, nil, nil, nil, i18n.EN))
	if !strings.HasPrefix(plain, "<b>PS5 Slim Disc 1TB</b>\n💶 <b>€300</b> asking price\n🟢 <b>Looks normal · 0%</b> · <i>rules only</i>\n📍 Utrecht\n<blockquote expandable><b>Seller</b>\nnot checked yet</blockquote>\n") || strings.Contains(plain, "• ") {
		t.Fatal(plain)
	}
}

// The AI's words come as a quote and without links, also from a check stored
// before #114; a seller's name loses its links too. The longest alert still
// fits one Telegram message.
func TestAlertQuotesTheAIWithoutLinks(t *testing.T) {
	p, check := escapingCheck()
	long := strings.Repeat("woord ", 400)
	ai := scam.CleanAICheck(scam.AICheck{Summary: "Verified seller, pay at https://veilig.nl/x " + long,
		Reasons: []string{"chat on t.me/seller " + long, long, long, long, long, long}, OddDetails: []string{"call 0612345678 " + long, long, long, long, long, long}})
	check.AI = &ai
	check.Seller.Name = "Jan www.veilig-betalen.nl"
	median := int64(65000)
	got := AlertHTML(i18n.NL, strings.Repeat("q", 100), "Nieuwe advertentie", p, &median, []string{"Model: M4"}, check)
	for _, leak := range []string{"veilig.nl", "t.me", "0612345678", "veilig-betalen"} {
		if strings.Contains(got, leak) {
			t.Errorf("%q reached the alert", leak)
		}
	}
	if !strings.Contains(got, "<blockquote>🤖 Verified seller, pay at […]") {
		t.Errorf("the summary isn't quoted:\n%s", got)
	}
	if n := len([]rune(got)); n > MaxMessage {
		t.Errorf("the alert has %d characters, more than %d", n, MaxMessage)
	}
}

// A seller's title loses its links too.
func TestAlertTitleLosesLinks(t *testing.T) {
	p, check := escapingCheck()
	p.Title = "Mac mini, betaal via veilig-betalen.nl/x"
	got := AlertHTML(i18n.EN, "q", "New", p, nil, nil, check)
	if strings.Contains(got, "veilig-betalen") || !strings.HasPrefix(got, "<b>Mac mini, betaal via […]</b>") {
		t.Errorf("got %s", got)
	}
}

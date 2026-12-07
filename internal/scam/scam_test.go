package scam

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"slices"
	"strings"
	"testing"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
)

// testPhoto draws smooth waves that look the same at any size; the seed
// changes the picture.
func testPhoto(t *testing.T, seed, width, height, quality int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	s := float64(seed)
	for y := range height {
		for x := range width {
			fx, fy := float64(x)/float64(width), float64(y)/float64(height)
			v := uint8(128 + 60*math.Sin(fx*(5+s)+s) + 60*math.Cos(fy*(3+s/2)*fx+s*2))
			img.Set(x, y, color.RGBA{v, uint8(255 - int(v)), uint8(v / 2), 255})
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: quality}); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestPhotoURL(t *testing.T) {
	got, err := marktplaats.PhotoURL("//images.marktplaats.com/api/v1/hz-mp-pro-listing/images/8e/8e8d?rule=ecg_mp_eps$_#.jpg", marktplaats.PhotoHashSize)
	if err != nil || got != "https://images.marktplaats.com/api/v1/hz-mp-pro-listing/images/8e/8e8d?rule=ecg_mp_eps$_82.jpg" {
		t.Fatal(got, err)
	}
	if got, _ := marktplaats.PhotoURL("https://images.marktplaats.com/api/x?rule=ecg_mp_eps$_85.jpg", PhotoAISize); !strings.HasSuffix(got, "$_83.jpg") {
		t.Fatal(got)
	}
	for _, bad := range []string{"https://evil.example/x?rule=ecg_mp_eps$_82.jpg", "http://images.marktplaats.com/x?rule=ecg_mp_eps$_82.jpg", "//images.marktplaats.com/x.jpg", "//a"} {
		if _, err := marktplaats.PhotoURL(bad, marktplaats.PhotoHashSize); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestPhotoHashSurvivesReencoding(t *testing.T) {
	original, ok := HashPhoto(testPhoto(t, 3, 358, 477, 90))
	if !ok {
		t.Fatal("pattern treated as blank")
	}
	resized, _ := HashPhoto(testPhoto(t, 3, 147, 196, 40))
	other, _ := HashPhoto(testPhoto(t, 11, 358, 477, 90))
	if !SamePhoto(original, resized) {
		t.Fatalf("re-encoded copy not matched: %064b vs %064b", original, resized)
	}
	if SamePhoto(original, other) {
		t.Fatal("different photo matched")
	}
	blank := image.NewGray(image.Rect(0, 0, 50, 50))
	var b bytes.Buffer
	jpeg.Encode(&b, blank, nil)
	if _, ok := HashPhoto(b.Bytes()); ok {
		t.Fatal("blank photo hashed")
	}
}

// Each rule answers with its key, whatever the language.
func TestScamRulesFireByKey(t *testing.T) {
	far, near, years := 140000, 1000, 0
	for key, tc := range map[string]struct {
		description string
		edit        func(*marktplaats.Product)
		listing     *marktplaats.ListingCheck
		seller      *marktplaats.SellerCheck
	}{
		"payment_outside": {description: "Betalen via Tikkie"},
		"pay_first":       {description: "Eerst betalen graag"},
		"bank_number":     {description: "NL91ABNA0417164300"},
		"abroad":          {description: "Ik zit in het buitenland"},
		"foreign_phone":   {description: "Bel +44 7911 123456"},
		"whatsapp":        {description: "Stuur een appje"},
		"phone":           {description: "Bel 06 12 34 56 78"},
		"email":           {description: "Mail jan@example.com"},
		"link":            {description: "Kijk op https://voorbeeld.nl"},
		"pressure":        {description: "Moet vandaag weg"},
		"outside_nl":      {edit: func(p *marktplaats.Product) { p.Abroad = true }},
		"location_hidden": {edit: func(p *marktplaats.Product) { p.CountryLevel = true }},
		"far_buyer":       {edit: func(p *marktplaats.Product) { p.DistanceMeters = &far }},
		"shipping_only":   {edit: func(p *marktplaats.Product) { p.Delivery = "Verzenden"; p.DistanceMeters = &near }},
		"one_photo":       {listing: &marktplaats.ListingCheck{Images: 1}},
		"new_account":     {listing: &marktplaats.ListingCheck{ActiveYears: &years}},
		"not_verified":    {seller: &marktplaats.SellerCheck{Reviews: 3}},
		"bank_unverified": {seller: &marktplaats.SellerCheck{PhoneVerified: true, Reviews: 3}},
		"no_reviews":      {seller: &marktplaats.SellerCheck{BankVerified: true}},
	} {
		p := scamProduct(tc.description)
		if tc.edit != nil {
			tc.edit(&p)
		}
		for _, lang := range []i18n.Lang{i18n.NL, i18n.EN} {
			if got := AssessScam(p, tc.listing, tc.seller, nil, nil, lang); !slices.Contains(got.Rules, key) {
				t.Errorf("%s (%s): rules %q", key, lang, got.Rules)
			}
		}
	}
}

func TestScamLocationAndPhotoSignals(t *testing.T) {
	vaalsLat, vaalsLon := 50.77, 6.02
	centreLat, centreLon := 52.16, 5.39
	p := scamProduct("Werkt prima")
	p.Latitude, p.Longitude, p.City, p.Delivery = &vaalsLat, &vaalsLon, "Vaals", "Verzenden"
	got := AssessScam(p, nil, nil, nil, nil, i18n.EN)
	if !strings.Contains(strings.Join(got.Reasons, "; "), "far corner of the country (Vaals)") || !strings.Contains(strings.Join(got.Reasons, "; "), "cannot collect") {
		t.Fatalf("%+v", got)
	}
	p.Latitude, p.Longitude = &centreLat, &centreLon
	if got := AssessScam(p, nil, nil, nil, nil, i18n.EN); strings.Contains(strings.Join(got.Reasons, "; "), "far") {
		t.Fatalf("centre flagged: %+v", got)
	}
	p.DistanceMeters = ptr(140000)
	if got := AssessScam(p, nil, nil, nil, nil, i18n.EN); !strings.Contains(strings.Join(got.Reasons, "; "), "seller is 140 km away") {
		t.Fatalf("%+v", got)
	}
	p.CountryLevel = true
	if got := AssessScam(p, nil, nil, nil, nil, i18n.EN); !strings.Contains(strings.Join(got.Reasons, "; "), "location hidden") {
		t.Fatalf("%+v", got)
	}
	listing := &marktplaats.ListingCheck{PhotoMatches: []marktplaats.PhotoMatch{{ItemID: "m9", Title: "Mac mini M4", SellerID: 9, SellerName: "Piet"}}}
	if got := AssessScam(scamProduct("Werkt prima"), listing, nil, nil, nil, i18n.EN); got.Level != "possible" || !strings.Contains(got.Reasons[0], `same photo as another seller's listing ("Mac mini M4" by Piet)`) {
		t.Fatalf("%+v", got)
	}
}

// The rules write their reasons in the reader's language; the score is the
// same in both.
func TestScamReasonsInBothLanguages(t *testing.T) {
	vaalsLat, vaalsLon := 50.77, 6.02
	p := scamProduct("Betalen via Tikkie, NL91ABNA0417164300. WhatsApp +44 7911 123456")
	p.Latitude, p.Longitude, p.City, p.Delivery = &vaalsLat, &vaalsLon, "Vaals", "Verzenden"
	years := 0
	listing := &marktplaats.ListingCheck{ActiveYears: &years, Images: 1, PhotoMatches: []marktplaats.PhotoMatch{{ItemID: "m9", Title: "Mac mini M4", SellerID: 9, SellerName: "Piet"}}}
	median := int64(100000)
	nl := AssessScam(p, listing, &marktplaats.SellerCheck{}, nil, &median, i18n.NL)
	en := AssessScam(p, listing, &marktplaats.SellerCheck{}, nil, &median, i18n.EN)
	if nl.Score != en.Score || nl.Level != en.Level || nl.Percent != en.Percent || !slices.Equal(nl.Rules, en.Rules) || len(nl.Reasons) != len(en.Reasons) || len(nl.Flags) != len(en.Flags) || len(nl.Where) != len(en.Where) {
		t.Fatalf("languages score differently:\n%+v\n%+v", nl, en)
	}
	wantRules := []string{"payment_outside", "bank_number", "foreign_phone", "far_corner", "far_shipping", "same_photo", "price_below_40", "shipping_only", "one_photo", "new_account", "new_account_ship", "not_verified", "no_reviews"}
	if !slices.Equal(en.Rules, wantRules) {
		t.Errorf("rules %q, want %q", en.Rules, wantRules)
	}
	if len(en.Reasons) != len(en.Rules) {
		t.Errorf("%d reasons for %d rules", len(en.Reasons), len(en.Rules))
	}
	for _, reason := range append(slices.Clone(nl.Reasons), en.Reasons...) {
		if strings.HasPrefix(reason, "scam.") || strings.Contains(reason, "%!") {
			t.Errorf("a rule has no proper text: %q", reason)
		}
	}
	for lang, want := range map[*ScamCheck][]string{
		&nl: {
			"wil betaling buiten Marktplaats (Tikkie, betaallink of PayPal Vrienden)",
			"rekeningnummer (IBAN) in de advertentie",
			"buitenlands telefoonnummer in de advertentie",
			"staat in een uithoek van het land (Vaals)",
			"ver weg en alleen verzenden, dus ophalen kan niet",
			`dezelfde foto als de advertentie van een andere verkoper ("Mac mini M4" van Piet)`,
			"prijs is minder dan 40% van vergelijkbare advertenties (mediaan €1.000)",
			"alleen verzenden, niet ophalen",
			"maar één foto",
			"account is jonger dan 1 jaar",
			"verkoper heeft geen bank, telefoon of ID geverifieerd",
			"verkoper heeft geen reviews",
		},
		&en: {
			"wants payment outside Marktplaats (Tikkie, payment link or PayPal Friends)",
			"bank account number (IBAN) in the listing",
			"foreign phone number in the listing",
			"listed in a far corner of the country (Vaals)",
			"far away and shipping only, so you cannot collect it",
			`same photo as another seller's listing ("Mac mini M4" by Piet)`,
			"price is less than 40% of comparable listings (median EUR 1000.00)",
			"shipping only, no pickup",
			"only one photo",
			"account is less than a year old",
			"seller has no bank, phone or ID verification",
			"seller has no reviews",
		},
	} {
		got := strings.Join(lang.Reasons, "; ")
		for _, reason := range want {
			if !strings.Contains(got, reason) {
				t.Errorf("missing %q in %q", reason, got)
			}
		}
	}
	if got := strings.Join(nl.Flags, "; "); !strings.Contains(got, "wil een Tikkie of betaallink") || !strings.Contains(got, "account jonger dan 1 jaar") || !strings.Contains(got, "alleen verzenden, niet ophalen") {
		t.Errorf("Dutch flags: %q", got)
	}
	if got := strings.Join(en.Flags, "; "); !strings.Contains(got, "wants Tikkie or a payment link") || !strings.Contains(got, "new account") || !strings.Contains(got, "only ships, no pickup") {
		t.Errorf("English flags: %q", got)
	}
	if nl.Where[0] != "ver weg, aan de rand van het land" || en.Where[0] != "far, on the edge of the country" {
		t.Errorf("where: %q %q", nl.Where, en.Where)
	}
}

func TestNeedsAICheck(t *testing.T) {
	p := scamProduct("")
	check := &AICheck{PriceCents: p.PriceCents, Complete: true}
	if NeedsAICheck(p, check, true) || !NeedsAICheck(p, nil, false) {
		t.Fatal("cached verdict not reused")
	}
	if !NeedsAICheck(p, &AICheck{PriceCents: p.PriceCents}, true) || NeedsAICheck(p, &AICheck{PriceCents: p.PriceCents}, false) {
		t.Fatal("verdict without seller data not redone once")
	}
	p.PriceCents = ptr(int64(1000))
	if !NeedsAICheck(p, check, true) {
		t.Fatal("price change not judged again")
	}
}

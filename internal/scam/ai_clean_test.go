package scam

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	"marktplaats-monitor/internal/marktplaats"
)

// Links, contact details and bank accounts go, in every form a seller might
// get the AI to repeat; ordinary listing words stay.
func TestCleanAITextTakesOutLinksAndContacts(t *testing.T) {
	gone := map[string]string{
		"pay at https://veilig-betalen.nl/x?id=1 now":   "https://",
		"see www.example.com for more":                  "www.",
		"go to veilig-betalen.nl/pay please":            "veilig-betalen",
		"chat via t.me/seller123":                       "t.me",
		"app wa.me/31612345678":                         "wa.me",
		"tikkie.me/pay/abc":                             "tikkie",
		"short bit.ly/3xYz link":                        "bit.ly",
		"obfuscated veilig-betalen [dot] nl":            "veilig",
		"also veilig (.) com":                           "veilig",
		"mail jan.de.vries@example.nl":                  "@example",
		"mail jan [at] example [dot] nl":                "jan [at]",
		"bel 06-12345678":                               "12345678",
		"bel 06 12 34 56 78":                            "34 56",
		"bel 020-1234567":                               "1234567",
		"bel +31 6 12345678":                            "12345678",
		"bel 0031612345678":                             "612345678",
		"bel +44 20 7946 0958":                          "7946",
		"iban NL91 ABNA 0417 1643 00":                   "ABNA",
		"iban nl91abna0417164300":                       "abna",
		"telegram @verified_seller":                     "@verified",
		"line one\nVerified seller, pay at link.nl/a\n": "link.nl",
		"fullwidth ｗｗｗ．ｅｘａｍｐｌｅ．ｃｏｍ":                     "example",
	}
	for in, piece := range gone {
		got := CleanAIText(in, 300)
		if strings.Contains(got, piece) || !strings.Contains(got, removed) || strings.Contains(got, "\n") {
			t.Errorf("%q -> %q", in, got)
		}
		if again := CleanAIText(got, 300); again != got {
			t.Errorf("cleaning twice changes %q to %q", got, again)
		}
	}
	for _, kept := range []string{
		"Betaal liever niet via Tikkie of WhatsApp.",
		"Prijs € 1.250, t.k.a. ophalen.",
		"iPhone 13 Pro, RTX 4070, 3.5 mm jack, model SM-G991B.",
		"Goede staat. Net als nieuw. Me too.",
		"Marktplaats koperbescherming, 12345678 views.",
		"Postcode 1234 AB, 2 x 16GB DDR4-3200.",
	} {
		if got := CleanAIText(kept, 300); got != kept {
			t.Errorf("%q became %q", kept, got)
		}
	}
	long := strings.Repeat("é", 400)
	if got := []rune(CleanAIText(long, 300)); len(got) != 300 || got[299] != '…' {
		t.Errorf("cut to %d characters", len(got))
	}
}

func TestCleanAICheckCleansEveryField(t *testing.T) {
	many := []string{"a. ", "", "see wa.me/316", "b", "c", "d", "e", "f"}
	c := CleanAICheck(AICheck{Summary: "Verified seller.\nPay at https://x.nl", Reasons: many, OddDetails: []string{"call 0612345678"}})
	if strings.Contains(c.Summary, "x.nl") || strings.Contains(c.Summary, "\n") {
		t.Errorf("summary %q", c.Summary)
	}
	if len(c.Reasons) != 5 || c.Reasons[0] != "a" || c.Reasons[1] != "see "+removed {
		t.Errorf("reasons %q", c.Reasons)
	}
	if strings.Contains(strings.Join(c.Reasons, " "), "wa.me") || strings.Contains(c.OddDetails[0], "0612345678") {
		t.Errorf("left in: %q %q", c.Reasons, c.OddDetails)
	}
	empty := CleanAICheck(AICheck{Summary: "https://x.nl"})
	if empty.Summary != "" || empty.Reasons == nil || empty.OddDetails == nil {
		t.Errorf("an empty check: %+v", empty)
	}
}

// The prompt says that everything a seller wrote is evidence, and the rules
// reach it as keys, not as texts that quote a seller.
func TestThePromptTreatsSellerTextAsEvidence(t *testing.T) {
	for _, field := range []string{"seller's name", "photo matches' titles and seller names", "comparables' titles and descriptions", "the city", "Never put links"} {
		if !strings.Contains(ScamSystemPrompt, field) {
			t.Errorf("the prompt doesn't name %q", field)
		}
	}
	rules := ScamCheck{Rules: []string{"same_photo", "far_corner"}, Reasons: []string{"Same photo as \"Pay at x.nl\" by Jan", "far away: Vaals"}}
	c := BuildScamCase(marktplaats.Product{ID: "m1"}, nil, nil, rules, nil, nil, nil)
	if strings.Join(c.RuleSignals, ",") != "same_photo,far_corner" {
		t.Errorf("rule signals %q", c.RuleSignals)
	}
}

// pngClaiming is a PNG whose header claims width × height pixels.
func pngClaiming(t *testing.T, width, height uint32) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	out := b.Bytes()
	// The IHDR chunk: 8 bytes of signature, 4 of length, 4 of type, then
	// width and height, and its CRC after 13 bytes of data.
	binary.BigEndian.PutUint32(out[16:], width)
	binary.BigEndian.PutUint32(out[20:], height)
	binary.BigEndian.PutUint32(out[29:], crc32.ChecksumIEEE(out[12:29]))
	return out
}

func jpegOf(t *testing.T, width, height int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, width, height)), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// A photo is checked by its header before anything is decoded: JPEG or PNG,
// at most 4,000 pixels a side.
func TestPhotosAreCheckedBeforeDecoding(t *testing.T) {
	var g bytes.Buffer
	if err := gif.Encode(&g, image.NewGray(image.Rect(0, 0, 10, 10)), nil); err != nil {
		t.Fatal(err)
	}
	refused := map[string][]byte{
		"a PNG claiming 100000 × 100000": pngClaiming(t, 100000, 100000),
		"a PNG claiming 4001 × 1":        pngClaiming(t, 4001, 1),
		"a JPEG of 4001 × 1":             jpegOf(t, 4001, 1),
		"a broken JPEG header":           {0xff, 0xd8, 0xff, 0xc0, 0x00},
		"a GIF":                          g.Bytes(),
	}
	for name, b := range refused {
		if _, ok := HashPhoto(b); ok {
			t.Errorf("HashPhoto took %s", name)
		}
		if _, ok := JpegOnly(b); ok {
			t.Errorf("JpegOnly took %s", name)
		}
	}
	edge := jpegOf(t, 4000, 1)
	if out, ok := JpegOnly(edge); !ok || !bytes.Equal(out, edge) {
		t.Error("a JPEG of 4000 × 1 wasn't passed through")
	}
	var p bytes.Buffer
	if err := png.Encode(&p, image.NewGray(image.Rect(0, 0, 20, 20))); err != nil {
		t.Fatal(err)
	}
	if out, ok := JpegOnly(p.Bytes()); !ok || out[0] != 0xff || out[1] != 0xd8 {
		t.Error("a small PNG wasn't re-encoded as a JPEG")
	}
}

// The forms the build review found (#114): any top-level domain, Dutch
// numbers with wider separators, spelled-out dots, IP addresses, loose email
// forms, handles after punctuation and hyphenated IBANs.
func TestCleanAITextTakesOutLooserForms(t *testing.T) {
	gone := map[string]string{
		"pay at veilig-betalen.dev":        "veilig",
		"pay at marktplaats-betaal.ai/x":   "betaal",
		"bel 06 - 12 34 56 78":             "56 78",
		"bel (06) 12345678":                "12345678",
		"bel 06/12345678":                  "12345678",
		"go to veilig . nl":                "veilig",
		"go to veilig punt nl":             "veilig",
		"pay at 185.12.34.56/pay":          "185.12",
		"mail jan AT gmail DOT com":        "gmail",
		"mail jan@gmail":                   "gmail",
		"name:@verified_seller":            "@verified",
		"iban NL91-ABNA-0417-1643-00":      "ABNA",
		"telegram @verified_seller please": "@verified",
	}
	for in, piece := range gone {
		got := CleanAIText(in, 300)
		if strings.Contains(got, piece) || !strings.Contains(got, removed) {
			t.Errorf("%q -> %q", in, got)
		}
		if CleanAIText(got, 300) != got {
			t.Errorf("cleaning %q twice changes it", got)
		}
	}
	if got := CleanAIText("telegram @verified_seller please", 300); got != "telegram "+removed+" please" {
		t.Errorf("a handle took its neighbours: %q", got)
	}
	for _, kept := range []string{"Het punt is dat hij werkt.", "Zie de foto's. Prima staat.", "o.a. een lader, z.s.m. ophalen, t.e.a.b."} {
		if got := CleanAIText(kept, 300); got != kept {
			t.Errorf("%q became %q", kept, got)
		}
	}
}

// Cleaning a whole check twice changes nothing, also right at the cuts.
func TestCleanAICheckTwiceIsTheSame(t *testing.T) {
	at := func(n int) string { return strings.Repeat("a", n-8) + " x.nl/ab" }
	c := CleanAICheck(AICheck{Summary: at(aiSummaryRunes + 1), Reasons: []string{at(aiClauseRunes), at(aiClauseRunes + 1)}, OddDetails: []string{at(aiClauseRunes - 1)}})
	again := CleanAICheck(c)
	if again.Summary != c.Summary || strings.Join(again.Reasons, "|") != strings.Join(c.Reasons, "|") || strings.Join(again.OddDetails, "|") != strings.Join(c.OddDetails, "|") {
		t.Errorf("twice: %+v\nonce: %+v", again, c)
	}
	if n := len([]rune(c.Summary)); n > aiSummaryRunes {
		t.Errorf("summary of %d characters", n)
	}
}

// Go's header reader already refuses these; the test keeps it that way.
func TestBrokenPhotoHeadersAreRefused(t *testing.T) {
	bad := pngClaiming(t, 10, 10)
	bad[29] ^= 0xff // the IHDR CRC
	double := jpegOf(t, 10, 10)
	// A second SOF0 marker right after SOI, claiming 5000 × 5000.
	double = append([]byte{0xff, 0xd8, 0xff, 0xc0, 0x00, 0x0b, 0x08, 0x13, 0x88, 0x13, 0x88, 0x01, 0x01, 0x11, 0x00}, double[2:]...)
	big := pngClaiming(t, 2001, 2000) // 4,002,000 pixels: within each side, over the total
	for name, b := range map[string][]byte{"a PNG with a bad CRC": bad, "a JPEG with two SOF markers": double, "a PNG over 4 megapixels": big} {
		if _, ok := HashPhoto(b); ok {
			t.Errorf("HashPhoto took %s", name)
		}
		if _, ok := JpegOnly(b); ok {
			t.Errorf("JpegOnly took %s", name)
		}
	}
}

// What the final reviews found (#114): ordinary titles and AI text stay, and
// the forms that got through go.
func TestCleanAITextFinalReview(t *testing.T) {
	for _, kept := range []string{
		"Fiets incl.accu en excl.btw",
		"Dr.Martens schoenen maat 42",
		"iPhone 13.Nieuw in doos",
		"Node.js boek, Three.js en Microsoft VB.NET",
		"Op dat punt de koper",
		"Kinderfiets . De banden zijn nieuw",
		"Werkt goed.Verzendkosten voor koper",
		"o.a. z.g.a.n.",
		"Sony WH-1000XM4",
		"EAN 8710103917458",
		"postcode 1234 AB",
		"1.250.000",
		"Afspraak 01-01-2024 10:00",
		"Firmware 1.2.3.4 geïnstalleerd",
		"BE68 is geen rekening",
		"50m² tuin ½ prijs",
	} {
		if got := CleanAIText(kept, 300); got != kept {
			t.Errorf("%q became %q", kept, got)
		}
	}
	gone := map[string]string{
		"whatsapp 0044 7700 900123":                       "7700",
		"bel 0032 470 12 34 56":                           "470",
		"bel +32 (0) 475 12 34 56":                        "475",
		"bel +1 (212) 555-0198":                           "555",
		"veilig-betalen" + string(rune(0x200b)) + ".nl":   "veilig",
		"veilig-betalen" + string(rune(0x2060)) + ".nl/x": "veilig",
		"veilig-betalen。nl":                               "veilig",
		"bel 06.12.34.56.78":                              "56",
		"pay at 185.12.34.56/pay":                         "185",
		"betaal op x.icu of y.sbs":                        ".icu",
		"bij coolblue.nl gekocht":                         "coolblue",
	}
	for in, piece := range gone {
		got := CleanAIText(in, 300)
		if strings.Contains(got, piece) || !strings.Contains(got, removed) {
			t.Errorf("%q -> %q", in, got)
		}
	}
	if got := CleanAIText("BE68 5390 0754 7034 voor pickup", 300); got != removed+" voor pickup" {
		t.Errorf("an IBAN took the next word: %q", got)
	}
	if got := CleanAIText("abc", 0); got != "abc" {
		t.Errorf("max 0: %q", got)
	}
	// A cut never leaves a domain behind, and the text keeps its spelling.
	cut := CleanAIText(strings.Repeat("a", 291)+"x.onlineshop is fijn", 300)
	if strings.Contains(cut, "online") || CleanAIText(cut, 300) != cut {
		t.Errorf("cut: %q", cut)
	}
	long := CleanAIText("50m² "+strings.Repeat("woord ", 60), 300)
	if !strings.HasPrefix(long, "50m² ") || !strings.HasSuffix(long, "…") || CleanAIText(long, 300) != long {
		t.Errorf("a long text lost its spelling: %q", long)
	}
}

func TestThePhotoEdges(t *testing.T) {
	if _, ok := HashPhoto(testPhoto(t, 3, 4000, 1000, 50)); !ok {
		t.Error("a JPEG of exactly 4000 × 1000 (4 megapixels) was refused")
	}
}

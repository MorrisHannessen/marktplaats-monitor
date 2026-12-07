package guard

import (
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/config"
)

// pickupInput is input() at an agreed price, pickup allowed on Tuesday
// evenings within 10 km, the product 4 km away, and the seller's address
// masked as <ADDRESS 1>.
func pickupInput() Input {
	in := input()
	in.State = buyer.Agreed
	in.Rules.Pickup.Allowed = true
	in.Rules.Pickup.MaxKm = 10
	in.PickupTimes = []config.PickupTime{{Day: "tue", From: "18:00", To: "21:00"}}
	in.DistanceMeters = ptr(4000)
	in.Places = map[string]string{"<ADDRESS 1>": "Dorpsstraat 1, Utrecht"}
	return in
}

// tuesday19 is Tuesday 2 March 2027, 19:00 in Amsterdam: a day after now.
var tuesday19 = time.Date(2027, 3, 2, 18, 0, 0, 0, time.UTC)

func confirm(at time.Time) Proposal {
	return Proposal{Tool: ConfirmPickup, Text: "Top, om " + at.In(amsterdam).Format("15:04") + " kom ik hem halen.", PickupAt: at, Place: "<ADDRESS 1>", SellerName: "Jan", Reason: "afgesproken"}
}

func TestConfirmPickup(t *testing.T) {
	r := Check(pickupInput(), confirm(tuesday19))
	if r.Step == nil || r.Step.To != buyer.PickupPlanned || r.Step.Pickup == nil {
		t.Fatalf("a pickup inside the limits isn't planned: %+v", r)
	}
	if p := r.Step.Pickup; p.Place != "Dorpsstraat 1, Utrecht" || p.SellerName != "Jan" || !p.At.Equal(tuesday19) {
		t.Fatalf("pickup %+v", p)
	}
	if err := r.Step.Validate(); err != nil {
		t.Fatal(err)
	}
	// In pickup_planned: a move, without a state.
	in := pickupInput()
	in.State = buyer.PickupPlanned
	if r := Check(in, confirm(tuesday19.Add(time.Hour))); r.Step == nil || r.Step.To != "" || r.Step.Pickup == nil {
		t.Fatalf("a move: %+v", r)
	}
}

func TestConfirmPickupRefused(t *testing.T) {
	type c struct {
		name   string
		change func(*Input, *Proposal)
		kind   buyer.QuestionKind
		held   bool
	}
	for _, tc := range []c{
		{"pickup off", func(in *Input, _ *Proposal) { in.Rules.Pickup.Allowed = false }, buyer.AboutUnclear, false},
		{"before a deal", func(in *Input, _ *Proposal) { in.State = buyer.Negotiating }, buyer.AboutUnclear, false},
		{"too soon", func(_ *Input, p *Proposal) { *p = confirm(now.Add(time.Hour)) }, buyer.AboutUnclear, false},
		{"too late", func(_ *Input, p *Proposal) { *p = confirm(tuesday19.Add(21 * 24 * time.Hour)) }, buyer.AboutUnclear, false},
		{"unknown place", func(_ *Input, p *Proposal) { p.Place = "<ADDRESS 2>" }, buyer.AboutUnclear, false},
		{"our address", func(_ *Input, p *Proposal) { p.Place = "<ADDRESS>" }, buyer.AboutUnclear, false},
		{"outside the times", func(_ *Input, p *Proposal) { *p = confirm(tuesday19.Add(3 * time.Hour)) }, buyer.AboutSomeElse, true},
		{"too far", func(in *Input, _ *Proposal) { in.DistanceMeters = ptr(25000) }, buyer.AboutSomeElse, true},
		{"distance unknown", func(in *Input, _ *Proposal) { in.DistanceMeters = nil }, buyer.AboutSomeElse, true},
		{"our phone", func(_ *Input, p *Proposal) { p.Text = "Prima, om 19:00. Bel me op 06 12345678" }, buyer.AboutContact, true},
		{"time not in the text", func(_ *Input, p *Proposal) { p.Text = "Top, tot dan!" }, buyer.AboutUnclear, false},
		{"another time in the text", func(_ *Input, p *Proposal) { p.Text = "Top, om 18:00 dan." }, buyer.AboutUnclear, false},
		{"a place the seller didn't give", func(_ *Input, p *Proposal) { p.Place = "Utrecht centrum" }, buyer.AboutUnclear, false},
	} {
		in, p := pickupInput(), confirm(tuesday19)
		tc.change(&in, &p)
		r := Check(in, p)
		if r.Step != nil || r.Question == nil || r.Question.Kind != tc.kind || hasStep(r.Question.Step) != tc.held {
			t.Errorf("%s: %+v", tc.name, r)
		}
	}
	// The user's yes to a far pickup holds for moving it.
	in := pickupInput()
	in.DistanceMeters, in.DistanceOK = ptr(25000), true
	if r := Check(in, confirm(tuesday19)); r.Step == nil {
		t.Fatalf("a far pickup the user said yes to: %+v", r)
	}
	// A seller's name that is a placeholder isn't kept.
	p := confirm(tuesday19)
	p.SellerName = "<PHONE>"
	if r := Check(pickupInput(), p); r.Step == nil || r.Step.Pickup.SellerName != "" {
		t.Fatalf("a placeholder name: %+v", r)
	}
}

func TestNoBidAfterADeal(t *testing.T) {
	for _, state := range []buyer.State{buyer.Agreed, buyer.PickupPlanned} {
		in := pickupInput()
		in.State = state
		if r := Check(in, Proposal{Tool: PlaceBid, AmountCents: 20000}); r.Step != nil {
			t.Errorf("a bid in %s: %+v", state, r)
		}
	}
}

func TestSellerCancelled(t *testing.T) {
	in := pickupInput()
	in.State = buyer.PickupPlanned
	if r := Check(in, Proposal{Tool: SellerCancelled, Reason: "verkoper gaat niet door"}); r.Step == nil || r.Step.To != buyer.Lost {
		t.Fatalf("seller cancelled: %+v", r)
	}
	if r := Check(input(), Proposal{Tool: SellerCancelled}); r.Step != nil && r.Step.To == buyer.Lost {
		t.Fatalf("lost before a deal: %+v", r)
	}
}

func TestInPickupTimes(t *testing.T) {
	times := []config.PickupTime{{Day: "tue", From: "18:00", To: "21:00"}}
	for at, want := range map[time.Time]bool{
		tuesday19:                                     true,
		tuesday19.Add(-time.Hour):                     true,  // 18:00 Amsterdam
		tuesday19.Add(-time.Hour - 1):                 false, // 17:59
		tuesday19.Add(2 * time.Hour):                  false, // 21:00
		tuesday19.Add(-24 * time.Hour):                false, // Monday
		time.Date(2027, 7, 6, 17, 30, 0, 0, time.UTC): true,  // summer time: 19:30
	} {
		if got := InPickupTimes(at, times); got != want {
			t.Errorf("InPickupTimes(%v) = %v", at.In(amsterdam), got)
		}
	}
}

func TestMaskerNumbersSellerAddresses(t *testing.T) {
	m := &Masker{}
	a := m.Mask("Ophalen op Kerkstraat 12a", true)
	b := m.Mask("Of toch Beukenlaan 3? Nee, Kerkstraat 12a", true)
	ours := m.Mask("Ik woon op Lindenlaan 4", false)
	if a != "Ophalen op <ADDRESS 1>" || b != "Of toch <ADDRESS 2>? Nee, <ADDRESS 1>" || ours != "Ik woon op <ADDRESS>" {
		t.Fatalf("%q %q %q", a, b, ours)
	}
	if m.Places["<ADDRESS 1>"] != "Kerkstraat 12a" || len(m.Places) != 2 {
		t.Fatalf("places %v", m.Places)
	}
	if got, ok := resolvePlace("< address 1 >, Utrecht", m.Places); !ok || got != "Kerkstraat 12a, Utrecht" {
		t.Fatalf("resolvePlace: %q %v", got, ok)
	}
	// A numbered placeholder is still one in our own text.
	if r := Check(input(), Proposal{Tool: SendMessage, Text: "Tot zo op <ADDRESS 1>"}); r.Step != nil {
		t.Fatalf("a numbered placeholder goes out: %+v", r)
	}
	if !strings.Contains(maskTag.String(), "address") {
		t.Fatal("maskTag")
	}
}

func TestSellerAddressIsNoRisk(t *testing.T) {
	if k := SellerRisk("Ophalen kan op Kerkstraat 12a, 1234 AB Utrecht"); k != "" {
		t.Fatalf("a seller's own address is %s", k)
	}
	for _, text := range []string{"Mijn adres is Kerkstraat 12", "Het ophaaladres is Dorpsstraat 1", "Onze huisadres: Dam 1"} {
		if k := SellerRisk(text); k != "" {
			t.Errorf("a seller's own address %q is %s", text, k)
		}
	}
	for _, text := range []string{"Wat is je adres?", "Mag ik je telefoonnummer?", "Stuur je nummer even", "Stuur je huisadres maar",
		"Bel even als je er bent", "Mail me maar", "Hier is mijn nummer", "Even facetime?", "Wat is jouw woonadres"} {
		if k := SellerRisk(text); k != buyer.AboutContact {
			t.Errorf("%q is %q", text, k)
		}
	}
}

func TestHeldPickupExpiresBeforeIt(t *testing.T) {
	in := pickupInput()
	in.DistanceMeters = nil
	at := now.Add(5 * time.Hour)
	in.PickupTimes = []config.PickupTime{{Day: "mon", From: "00:00", To: "23:59"}}
	r := Check(in, confirm(at))
	if r.Question == nil || !r.Question.ExpiresAt.Equal(at.Add(-buyer.PickupMinAhead)) {
		t.Fatalf("expires %+v", r.Question)
	}
	if !strings.Contains(r.Question.Note, "ophalen: ") || strings.Contains(r.Question.Note, "Dorpsstraat") {
		t.Fatalf("note %q", r.Question.Note)
	}
}

// #1 of the final review: an address without a street suffix, a postcode or
// "ophalen op" is masked too; prices, times and sizes aren't.
func TestMaskBareAddresses(t *testing.T) {
	for _, s := range []string{"Lange Voorhout 12", "Mijn adres is Lange Voorhout 12, 2514 EE Den Haag", "Kom maar naar Noordeinde 68",
		"Je kunt hem halen op de Grote Markt 5 in Groningen", "Tot zaterdag, Dam 12"} {
		got := (&Masker{}).Mask(s, true)
		for _, word := range []string{"Voorhout", "Noordeinde", "Grote Markt", "Dam 12"} {
			if strings.Contains(got, word) {
				t.Errorf("Mask(%q) = %q", s, got)
			}
		}
	}
	for _, s := range []string{"Voor 250 is hij van jou", "PS5 Slim 825 GB", "Zaterdag 11 uur kan", "Kan het om 12:30?", "Deal voor 210", "Ik bied 250 euro"} {
		if got := (&Masker{}).Mask(s, true); got != s {
			t.Errorf("Mask(%q) = %q, want it unchanged", s, got)
		}
	}
	m := &Masker{}
	if got := m.Mask("Ophalen op Proefstraat 2, of Noordeinde 68", true); got != "Ophalen op <ADDRESS 1>, of <ADDRESS 2>" {
		t.Errorf("numbered: %q", got)
	}
}

func TestTimeInText(t *testing.T) {
	at := tuesday19 // 19:00 in Amsterdam
	for text, want := range map[string]bool{"om 19:00": true, "om 19.00": true, "19 uur": true, "om 7 uur": true, "om 19": true,
		"om 19:30": false, "om 9 uur": false, "119 uur": false, "tot dinsdag": false} {
		if got := timeInText(text, at); got != want {
			t.Errorf("timeInText(%q) = %v", text, got)
		}
	}
	if !timeInText("half 8 kan", at.Add(30*time.Minute)) {
		t.Error("half 8")
	}
}

// #8 of the final review: only a question about the distance marks the held
// step, so only a yes to that holds for moves.
func TestDistanceAsked(t *testing.T) {
	in := pickupInput()
	in.DistanceMeters = ptr(25000)
	if r := Check(in, confirm(tuesday19)); r.Question == nil || !hasStep(r.Question.Step) || !r.Question.Step.Pickup.DistanceAsked {
		t.Fatalf("too far: %+v", r)
	}
	if r := Check(pickupInput(), confirm(tuesday19.Add(3*time.Hour))); r.Question == nil || !hasStep(r.Question.Step) || r.Question.Step.Pickup.DistanceAsked {
		t.Fatalf("outside the times only: %+v", r)
	}
}

// #11 of the final review: after a deal a reserved listing is reserved for
// us. Before one it isn't lost either (#133): it may be reserved for us
// already; a message still goes, a bid is asked (TestCheckReserved).
func TestReservedAfterADeal(t *testing.T) {
	for _, s := range []buyer.State{buyer.Agreed, buyer.PickupPlanned} {
		in := pickupInput()
		in.State = s
		in.Listing.Status = "reserved"
		if r := Check(in, confirm(tuesday19)); r.Step == nil || r.Step.To == buyer.Lost {
			t.Fatalf("%s, reserved: %+v", s, r)
		}
	}
	in := input()
	in.Listing.Status = "reserved"
	if r := Check(in, Proposal{Tool: SendMessage, Text: "Hoi", Reason: "r"}); r.Step == nil || r.Step.To == buyer.Lost || len(r.Step.Send) != 1 {
		t.Fatalf("negotiating, reserved: %+v", r)
	}
	in = pickupInput()
	in.Listing.Status = "sold"
	if r := Check(in, confirm(tuesday19)); r.Step == nil || r.Step.To != buyer.Lost {
		t.Fatalf("agreed, sold: %+v", r)
	}
}

// A plain message after the deal (#146) may propose days and times inside
// the pickup times (Tuesday 18:00–21:00 and Monday 12:00–14:00 here; now is
// Monday 13:00 in Amsterdam) or the planned pickup's again, each time on its
// own day; any other day or time waits for the user, with the message held,
// and a time on a known date outside 2 hours to 14 days isn't sent at all.
func TestPlainMessagePickupTime(t *testing.T) {
	saturday11 := time.Date(2027, 3, 6, 10, 0, 0, 0, time.UTC)
	const ok, other, unclear = "", buyer.AboutSomeElse, buyer.AboutUnclear
	for _, tc := range []struct {
		text    string
		planned *time.Time
		want    buyer.QuestionKind
	}{
		{"Dinsdag om 19:00 of 20.00? Waar mag ik hem ophalen?", nil, ok},
		{"Morgen 19:00 kan ik.", nil, ok},
		{"Morgenavond om 7 kan ik.", nil, ok},
		{"Morgenavond tussen 18 en 20 past mij.", nil, ok},
		{"Half 8 's avonds morgen?", nil, ok},
		{"Kwart over half 8 morgenavond?", nil, ok},
		{"Dinsdag 19u30?", nil, ok},
		{"di 19:00 kan ik", nil, ok},
		{"Op 2 maart om 19:00?", nil, ok},
		{"Prima, € 12,50 erbij voor de tas is goed.", nil, ok},
		{"Dan wordt het 2.50 euro extra, prima.", nil, ok},
		{"Het is 1 uur rijden, dus dinsdag 19:00 past goed.", nil, ok},
		{"Goedemorgen! Waar mag ik hem ophalen?", nil, ok},
		{"Fijne zondag!", nil, ok},
		{"Ik ben er zo, om 19:00 dinsdag.", nil, ok},
		{"Zaterdag lukt mij helaas niet, kan dinsdag 19:00?", nil, ok},
		{"Maandag 18:00 kan ik niet, dinsdag 19:00 wel.", nil, ok},
		{"Tot zaterdag 11:00!", &saturday11, ok},
		{"Tot dan! Om 11:00 dus.", &saturday11, ok},
		{"Maandag 18:00 is goed", nil, other},
		{"Woensdag kan ook", nil, other},
		{"Woensdag?", nil, other},
		{"Dinsdag 14:00?", nil, other},
		{"Dinsdag 21:00?", nil, other},
		{"Morgen tussen 18 en 22 kan ik", nil, other},
		{"Morgen om 7 kan ik.", nil, other},
		{"Morgenochtend om 7 kan ik.", nil, other},
		{"Zondag om 19 uur?", nil, other},
		{"zo 14:00 kan ik", nil, other},
		{"Kwart voor 3 dinsdag?", nil, other},
		{"Dinsdag 10:00 of zaterdag 19:00?", nil, other},
		{"Dinsdag om 19:00. Om 19:00 zaterdag kan ook.", nil, other},
		{"Tot zaterdag 12:00!", &saturday11, other},
		{"Dinsdag 11:00?", &saturday11, other},
		{"Vandaag om 13:30?", nil, unclear},
		{"Op 30 maart om 19:00?", nil, unclear},
		{"Ik ben er over een uur, als dat past.", nil, unclear},
	} {
		in := plainInput()
		if tc.planned != nil {
			in.State, in.PlannedPickup = buyer.PickupPlanned, tc.planned
		}
		r := Check(in, Proposal{Tool: SendMessage, Text: tc.text})
		switch {
		case tc.want == ok:
			if r.Step == nil {
				t.Errorf("%q is refused: %+v", tc.text, r)
			}
		case r.Question == nil || r.Question.Kind != tc.want || hasStep(r.Question.Step) != (tc.want == other):
			t.Errorf("%q: want a %s question (held: %v), got %+v", tc.text, tc.want, tc.want == other, r)
		}
	}
	// Each time on its own day.
	in := plainInput()
	in.PickupTimes = append(in.PickupTimes, config.PickupTime{Day: "sat", From: "10:00", To: "16:00"})
	if r := Check(in, Proposal{Tool: SendMessage, Text: "Dinsdag 19:00 of zaterdag 11:00?"}); r.Step == nil {
		t.Errorf("each on its own day: %+v", r)
	}
	// "om 11" is 11:00: nobody picks up at 23:00.
	if r := Check(in, Proposal{Tool: SendMessage, Text: "Zaterdag om 11 uur kan ik."}); r.Step == nil {
		t.Errorf("om 11: %+v", r)
	}
	// The note gives both readings of "om 7".
	if r := Check(plainInput(), Proposal{Tool: SendMessage, Text: "Zondag om 7?"}); r.Question == nil || !strings.Contains(r.Question.Note, "07:00 of 19:00") {
		t.Errorf("note: %+v", r)
	}
	// A held message with "morgen" expires when today ends.
	if r := Check(plainInput(), Proposal{Tool: SendMessage, Text: "Morgen om 7 kan ik."}); r.Question == nil ||
		!r.Question.ExpiresAt.Equal(time.Date(2027, 3, 1, 23, 0, 0, 0, time.UTC)) {
		t.Errorf("expiry: %+v", r.Question)
	}
	// A reply to a seller's day outside the times offers another, turns it
	// down, or waits: "Prima, tot dan!" would agree.
	for text, want := range map[string]bool{
		"Ja prima, tot dan!": false, "Maandag lukt helaas niet, dinsdag 19:00?": true, "Is de oplader erbij?": true,
	} {
		in := plainInput()
		in.SellerText = "Kun je maandag om 18:00?"
		if r := Check(in, Proposal{Tool: SendMessage, Text: text}); (r.Step != nil) != want {
			t.Errorf("after the seller's Monday, %q: %+v", text, r)
		}
	}
	// Before the deal days and times are for other things; with pickup off,
	// one after the deal waits.
	in = plainInput()
	in.State = buyer.Negotiating
	if r := Check(in, Proposal{Tool: SendMessage, Text: "Maandag 18:00 is goed"}); r.Step == nil {
		t.Errorf("before the deal: %+v", r)
	}
	in = plainInput()
	in.Rules.Pickup.Allowed = false
	if r := Check(in, Proposal{Tool: SendMessage, Text: "Dinsdag 19:00 is goed"}); r.Step != nil {
		t.Errorf("pickup off: %+v", r)
	}
	// The text of confirm_pickup is checked for other times too.
	p := confirm(tuesday19)
	p.Text += " Of anders woensdag 19:00."
	if r := Check(pickupInput(), p); r.Step != nil {
		t.Errorf("confirm_pickup with another day: %+v", r)
	}
}

// plainInput is pickupInput with Monday 12:00–14:00 as well, and the listing
// open.
func plainInput() Input {
	in := pickupInput()
	in.PickupTimes = append(in.PickupTimes, config.PickupTime{Day: "mon", From: "12:00", To: "14:00"})
	in.Listing.Status = "open"
	return in
}

// The account's own details (#151) are found whole, written any way, and
// masked before the model reads them.
func TestOwnDetails(t *testing.T) {
	own := []string{"612345678", "Dam 12", "1012 JS"}
	for text, want := range map[string]bool{
		"Ik woon op dam 12": true, "Dam 12 is mijn adres": true, "Dam12a": true, "1012js": true, "postcode 1012 JS.": true,
		"bel 06-12345678": true, "+31 (0)6 1234 5678": true, "0031612345678": true,
		"Amsterdam 12.00": false, "Rotterdam 12 uur": false, "Dam 120": false, "Edam 12": false, "10121 JSX": false, "0612345679": false,
		"dam 12 dam 12": true,
	} {
		if got := hasContact(text, own); got != want && !(got && !want && hasContact(text, nil)) {
			t.Errorf("%q: %v, want %v", text, got, want)
		}
	}
	m := &Masker{Own: own}
	got := m.Mask("Mijn adres is dam 12, 1012 JS, bel 06 12345678. Nogmaals: dam 12 dam 12", false)
	if strings.Contains(got, "12345678") || strings.Contains(strings.ToLower(got), "dam") || strings.Contains(got, "1012") {
		t.Fatalf("masked %q", got)
	}
}

// An accept that names a time of day agrees it: checked like a plain message
// (#146); a day alone is a question for after the deal.
func TestAcceptPickupTime(t *testing.T) {
	in := plainInput()
	in.State, in.PriceSaid = buyer.Negotiating, []int64{28000}
	if r := Check(in, Proposal{Tool: Accept, AmountCents: 28000, Text: "Akkoord voor €280, ik haal hem maandag 18:00 op."}); r.Step != nil {
		t.Errorf("an accept with a time outside: %+v", r)
	}
	if r := Check(in, Proposal{Tool: Accept, AmountCents: 28000, Text: "Akkoord voor €280! Zaterdag ophalen?"}); r.Step == nil {
		t.Errorf("an accept with a day: %+v", r)
	}
}

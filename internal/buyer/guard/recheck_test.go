package guard

import (
	"slices"
	"testing"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/config"
)

// A number with a unit after it is no price (#131), with or without a space,
// with a money word before it or not.
func TestPricesSkipUnits(t *testing.T) {
	for s, want := range map[string][]int64{
		"256GB, vraag 400":       {40000},
		"voor 256 GB":            nil,
		"iPhone 13 voor 400":     {40000},
		"2 jaar oud, 250 euro":   {25000},
		"ophalen om 18 uur, 230": {23000},
		"€ 250":                  {25000},
		"250,- is goed":          {25000},
		"ok 230 is goed":         {23000},
		"Voor 250. M.v.g. Jan":   {25000},
		"250 u mag hem halen":    {25000},
		"kabel van 5m, 40":       {4000},
	} {
		got := Prices(s)
		for _, w := range want {
			if !slices.Contains(got, w) {
				t.Errorf("Prices(%q) = %v, misses %d", s, got, w)
			}
		}
		for _, bad := range []int64{25600, 200, 1800, 1300, 500} {
			if slices.Contains(got, bad) && !slices.Contains(want, bad) {
				t.Errorf("Prices(%q) = %v, has %d", s, got, bad)
			}
		}
	}
}

// accept never agrees to more than the seller asks now (#131).
func TestCheckAcceptCap(t *testing.T) {
	in := input()
	in.Rules.Price.MaxCents = ptr(int64(50000))
	in.PriceSaid = []int64{40000, 23000}
	in.AcceptCap = ptr(int64(23000))
	if r := Check(in, Proposal{Tool: Accept, AmountCents: 40000, Text: "Akkoord"}); r.Step != nil || r.Question == nil || r.Question.Kind != buyer.AboutPrice {
		t.Fatalf("an old asking price above the seller's newest: %+v", r)
	}
	if r := Check(in, Proposal{Tool: Accept, AmountCents: 23000, Text: "Akkoord"}); r.Step == nil {
		t.Fatalf("the seller's newest price: %+v", r)
	}
}

// A reserved listing isn't lost: a bid becomes a question with nothing held,
// and an accept a question that holds it.
func TestCheckReserved(t *testing.T) {
	in := input()
	in.Listing.Status = "reserved"
	r := Check(in, Proposal{Tool: PlaceBid, AmountCents: 20000})
	if r.Step != nil || r.Question == nil || len(r.Question.Step.Send) != 0 || r.Question.Step.To != "" {
		t.Fatalf("a bid on a reserved listing: %+v", r)
	}
	// An accept asks: reserved for us, or for someone else? A yes agrees.
	if r := Check(in, Proposal{Tool: Accept, AmountCents: 28000, Text: "Akkoord"}); r.Step != nil || r.Question == nil || r.Question.Step.To != buyer.Agreed {
		t.Fatalf("an accept on a reserved listing: %+v", r)
	}
}

// Recheck: a held step against the rules as they are now (#132).
func TestRecheck(t *testing.T) {
	was := input().Rules
	bid := buyer.Question{Kind: buyer.AboutConfirm, Step: buyer.Step{Send: []buyer.Send{{Kind: buyer.SendBid, AmountCents: 28000}}}}
	accept := buyer.Question{Kind: buyer.AboutConfirm, Step: buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Akkoord"}}, To: buyer.Agreed, AgreedCents: 28000}}
	message := buyer.Question{Kind: buyer.AboutConfirm, Step: buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Zou 290 ook gaan?"}}}}
	above := buyer.Question{Kind: buyer.AboutPrice, Step: buyer.Step{Send: []buyer.Send{{Kind: buyer.SendBid, AmountCents: 32000}}}}
	scamQ := buyer.Question{Kind: buyer.AboutScam, Step: bid.Step, Scam: &buyer.ScamSeen{Level: "possible", Percent: 40}}

	type tc struct {
		q      buyer.Question
		change func(*Input)
		refuse bool
	}
	cases := map[string]tc{
		"nothing changed":                   {bid, func(*Input) {}, false},
		"a yes above an unchanged max":      {above, func(*Input) {}, false},
		"a raised max":                      {above, func(in *Input) { in.Rules.Price.MaxCents = ptr(int64(35000)) }, false},
		"a lowered max, bid above":          {bid, func(in *Input) { in.Rules.Price.MaxCents = ptr(int64(27000)) }, true},
		"a lowered max, accept above":       {accept, func(in *Input) { in.Rules.Price.MaxCents = ptr(int64(27000)) }, true},
		"a lowered max, message above":      {message, func(in *Input) { in.Rules.Price.MaxCents = ptr(int64(28000)) }, true},
		"a lowered max, bid below":          {bid, func(in *Input) { in.Rules.Price.MaxCents = ptr(int64(29000)) }, false},
		"the max removed":                   {bid, func(in *Input) { in.Rules.Price.MaxCents = nil }, true},
		"the Koopregels off":                {bid, func(in *Input) { in.Rules.Mode = config.BuyModeOff }, true},
		"the listing gone":                  {accept, func(in *Input) { in.Listing.Status = "gone" }, true},
		"reserved, a bid":                   {bid, func(in *Input) { in.Listing.Status = "reserved" }, true},
		"reserved, an accept":               {accept, func(in *Input) { in.Listing.Status = "reserved" }, false},
		"the listing unknown":               {bid, func(in *Input) { in.Listing.Status = "" }, false},
		"the scam over the line":            {bid, func(in *Input) { in.Scam = Scam{Known: true, Level: "likely", Percent: 90} }, true},
		"the scam unknown":                  {bid, func(in *Input) { in.Scam = Scam{} }, false},
		"a scam question, the same verdict": {scamQ, func(in *Input) { in.Scam = Scam{Known: true, Level: "possible", Percent: 40} }, false},
		"a scam question, a higher verdict": {scamQ, func(in *Input) { in.Scam = Scam{Known: true, Level: "likely", Percent: 90} }, true},
		"bid listings turned off": {bid, func(in *Input) {
			in.Listing.BidListing = true
			in.Rules.BidListings.Allowed = false
		}, true},
		"the bid-listing max lowered": {bid, func(in *Input) {
			in.Listing.BidListing = true
			in.Rules.BidListings.Allowed = true
			in.Rules.BidListings.MaxCents = ptr(int64(26000))
		}, true},
	}
	for name, c := range cases {
		in := input()
		in.Rules.BidListings.Allowed = true
		c.change(&in)
		then := was
		then.BidListings.Allowed = true
		got := Recheck(in, then, in.Listing.BidListing, c.q)
		if (len(got) > 0) != c.refuse {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// No max when asked, one set since: an amount above it is refused, one
	// below holds.
	{
		then := was
		then.Price.MaxCents = nil
		in := input()
		in.Rules.Price.MaxCents = ptr(int64(10000))
		if got := Recheck(in, then, false, bid); len(got) == 0 {
			t.Error("a max set since: the bid above it holds")
		}
		in.Rules.Price.MaxCents = ptr(int64(30000))
		if got := Recheck(in, then, false, bid); len(got) != 0 {
			t.Errorf("a max set since, the bid below it: %+v", got)
		}
	}
	// A question that holds nothing has nothing to check.
	if got := Recheck(Input{}, was, false, buyer.Question{Kind: buyer.AboutSomeElse}); len(got) != 0 {
		t.Errorf("an empty step: %+v", got)
	}
}

// An accept at a price not on offer, or whose text names another price, is a
// question that holds nothing: a yes can't make it right (#131).
func TestCheckWrongPriceHoldsNothing(t *testing.T) {
	in := input()
	for name, p := range map[string]Proposal{
		"not named":     {Tool: Accept, AmountCents: 26000, Text: "Akkoord"},
		"above the cap": {Tool: Accept, AmountCents: 28000, Text: "Akkoord"},
		"another price": {Tool: Accept, AmountCents: 28000, Text: "Akkoord voor €350"},
	} {
		c := in
		if name == "above the cap" {
			c.AcceptCap = ptr(int64(25000))
		}
		r := Check(c, p)
		if r.Step != nil || r.Question == nil || r.Question.Kind != buyer.AboutPrice || len(r.Question.Step.Send) != 0 || r.Question.Step.To != "" {
			t.Errorf("%s: %+v", name, r)
		}
	}
	if r := Check(in, Proposal{Tool: Accept, AmountCents: 28000, Text: "Top, €280 is goed. Zaterdag 3 mei ophalen?"}); r.Step == nil {
		t.Fatalf("the agreed price and a date: %+v", r)
	}
}

// A held step against the listing as it is now (#132).
func TestRecheckListingChanged(t *testing.T) {
	was := input().Rules
	accept := buyer.Question{Kind: buyer.AboutConfirm, Step: buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Akkoord"}}, To: buyer.Agreed, AgreedCents: 28000}}
	in := input()
	in.Listing.AskingCents = ptr(int64(25000))
	if got := Recheck(in, was, false, accept); len(got) == 0 {
		t.Error("an agreement above the asking price now holds")
	}
	// A fixed price when asked, a bid listing with a lower max now.
	bid := buyer.Question{Kind: buyer.AboutConfirm, Step: buyer.Step{Send: []buyer.Send{{Kind: buyer.SendBid, AmountCents: 28000}}}}
	in = input()
	in.Listing.BidListing = true
	in.Rules.BidListings.Allowed = true
	in.Rules.BidListings.MaxCents = ptr(int64(25000))
	then := in.Rules
	if got := Recheck(in, then, false, bid); len(got) == 0 {
		t.Error("a bid above the bid-listing max holds once the listing became one")
	}
	if got := Recheck(in, then, true, bid); len(got) != 0 {
		t.Errorf("the same bid listing, the same rules: %+v", got)
	}
}

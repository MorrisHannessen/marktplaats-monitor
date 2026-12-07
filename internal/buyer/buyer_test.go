package buyer

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// The moves of the diagram in docs/BUYER.md, and no others.
func TestCanMove(t *testing.T) {
	allowed := map[[2]State]bool{
		{Found, Contacted}: true, {Contacted, Negotiating}: true, {Negotiating, Agreed}: true,
		{Agreed, PickupPlanned}: true, {Agreed, Ordered}: true, {PickupPlanned, Done}: true,
		{Ordered, Paid}: true, {Paid, Done}: true,
	}
	for _, from := range States {
		for _, to := range States {
			want := allowed[[2]State{from, to}]
			if from.Open() && (to == Lost || to == Cancelled || to == Stopped) {
				want = true
			}
			if got := CanMove(from, to); got != want {
				t.Errorf("CanMove(%s, %s) = %v, want %v", from, to, got, want)
			}
		}
	}
	if CanMove("unknown", Lost) || CanMove(Found, "unknown") {
		t.Error("an unknown state moves")
	}
}

func TestStates(t *testing.T) {
	for _, s := range States {
		if !s.Valid() {
			t.Errorf("%s is not valid", s)
		}
		final := s == Done || s == Lost || s == Cancelled || s == Stopped
		if s.Final() != final || s.Open() == final {
			t.Errorf("%s: Final %v, Open %v", s, s.Final(), s.Open())
		}
		// A question can come in every open state but the one that has one.
		if CanAsk(s) != (s.Open() && s != WaitingForYou) {
			t.Errorf("CanAsk(%s) = %v", s, CanAsk(s))
		}
	}
	if State("").Valid() || State("Found").Valid() {
		t.Error("an unknown state is valid")
	}
}

func TestStepValidate(t *testing.T) {
	ok := []Step{
		{},
		{Reason: "wacht op antwoord", SeenSeq: 3},
		{Send: []Send{{Kind: SendMessage, Text: "Hoi, is hij nog beschikbaar?"}, {Kind: SendBid, AmountCents: 25000}}},
		{Send: []Send{{Kind: SendWithdrawBid}}},
		{Send: []Send{{Kind: SendMessage, Text: "Deal voor 250"}}, To: Agreed, AgreedCents: 25000},
		{To: PickupPlanned, Pickup: &Pickup{At: time.Now(), Place: "Dorpsstraat 1"}},
		{Pickup: &Pickup{At: time.Now(), Place: "Dorpsstraat 1", SellerName: "Jan"}},
		{To: Stopped, Reason: "the seller wants a bank transfer"},
		{To: Lost},
		{To: Done},
	}
	for i, s := range ok {
		if err := s.Validate(); err != nil {
			t.Errorf("valid step %d: %v", i, err)
		}
	}
	long := strings.Repeat("a", MaxText+1)
	bad := map[string]Step{
		"pickup without a pickup":  {To: PickupPlanned},
		"pickup with another move": {To: Lost, Pickup: &Pickup{At: time.Now(), Place: "Dorpsstraat 1"}},
		"pickup without a place":   {To: PickupPlanned, Pickup: &Pickup{At: time.Now(), Place: " "}},
		"pickup without a time":    {To: PickupPlanned, Pickup: &Pickup{Place: "Dorpsstraat 1"}},
		"pickup name too long":     {To: PickupPlanned, Pickup: &Pickup{At: time.Now(), Place: "Dorpsstraat 1", SellerName: strings.Repeat("a", MaxPickupName+1)}},
		"empty message":            {Send: []Send{{Kind: SendMessage, Text: "  "}}},
		"long message":             {Send: []Send{{Kind: SendMessage, Text: long}}},
		"NUL in a message":         {Send: []Send{{Kind: SendMessage, Text: "a\x00b"}}},
		"invalid UTF-8":            {Send: []Send{{Kind: SendMessage, Text: "\xff"}}},
		"message with an amount":   {Send: []Send{{Kind: SendMessage, Text: "a", AmountCents: 1}}},
		"bid of 0":                 {Send: []Send{{Kind: SendBid}}},
		"negative bid":             {Send: []Send{{Kind: SendBid, AmountCents: -5}}},
		"bid over €100,000":        {Send: []Send{{Kind: SendBid, AmountCents: MaxCents + 1}}},
		"bid with text":            {Send: []Send{{Kind: SendBid, AmountCents: 1, Text: "a"}}},
		"withdraw with an amount":  {Send: []Send{{Kind: SendWithdrawBid, AmountCents: 1}}},
		"unknown kind":             {Send: []Send{{Kind: "order"}}},
		"too many sends":           {Send: []Send{{Kind: SendBid, AmountCents: 1}, {Kind: SendBid, AmountCents: 1}, {Kind: SendBid, AmountCents: 1}, {Kind: SendBid, AmountCents: 1}, {Kind: SendBid, AmountCents: 1}, {Kind: SendBid, AmountCents: 1}}},
		"unknown state":            {To: "won"},
		"to contacted":             {To: Contacted},
		"to waiting":               {To: WaitingForYou},
		"to cancelled":             {To: Cancelled},
		"ends and sends":           {To: Stopped, Send: []Send{{Kind: SendMessage, Text: "doei"}}},
		"agreed without a price":   {To: Agreed},
		"price without agreed":     {To: PickupPlanned, AgreedCents: 100},
		"agreed over €100,000":     {To: Agreed, AgreedCents: MaxCents + 1},
		"long reason":              {Reason: strings.Repeat("r", MaxNote+1)},
		"negative seen_seq":        {SeenSeq: -1},
		"agreed with a negative":   {To: Agreed, AgreedCents: -1},
		"withdraw with some words": {Send: []Send{{Kind: SendWithdrawBid, Text: "a"}}},
	}
	for name, s := range bad {
		if err := s.Validate(); !errors.Is(err, ErrInvalidStep) {
			t.Errorf("%s: %v, want ErrInvalidStep", name, err)
		}
	}
}

func TestQuestionValidate(t *testing.T) {
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	q := Question{Kind: AboutPrice, Note: "Verkoper vraagt €280", Step: Step{Send: []Send{{Kind: SendBid, AmountCents: 27000}}}, ExpiresAt: now.Add(time.Hour)}
	if err := q.Validate(now); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Question){
		"unknown kind":    func(q *Question) { q.Kind = "money" },
		"long note":       func(q *Question) { q.Note = strings.Repeat("n", MaxNote+1) },
		"expired already": func(q *Question) { q.ExpiresAt = now },
		"too far out":     func(q *Question) { q.ExpiresAt = now.Add(MaxWaitOn + time.Second) },
		"bad step":        func(q *Question) { q.Step.To = Contacted },
	} {
		bad := q
		change(&bad)
		if err := bad.Validate(now); !errors.Is(err, ErrInvalidStep) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAnswers(t *testing.T) {
	for _, a := range []Answer{Yes, No, Stop} {
		if !a.Valid() || a.HasText() || !a.CheckText("") || a.CheckText("x") {
			t.Errorf("%s: words are not part of it", a)
		}
	}
	for _, a := range []Answer{Instruct, Write} {
		if !a.Valid() || !a.HasText() || a.CheckText("") || a.CheckText("  ") || !a.CheckText("bied 265") || a.CheckText(strings.Repeat("x", MaxText+1)) {
			t.Errorf("%s: needs words", a)
		}
	}
	if Answer("ja").Valid() || Channel("email").Valid() || !Telegram.Valid() || !MCP.Valid() || !Dashboard.Valid() {
		t.Error("answers or channels")
	}
}

func TestWayTo(t *testing.T) {
	for _, c := range []struct {
		from, to State
		want     []State
	}{
		{Found, Agreed, []State{Contacted, Negotiating, Agreed}},
		{Negotiating, Done, []State{Agreed, PickupPlanned, Done}},
		{Agreed, Paid, []State{Ordered, Paid}},
		{Contacted, Lost, []State{Lost}},
		{WaitingForYou, Agreed, nil},
		{Paid, Agreed, nil},
		{Done, Lost, nil},
		{Found, Found, nil},
	} {
		if got := WayTo(c.from, c.to); !slices.Equal(got, c.want) {
			t.Errorf("%s to %s: %v, want %v", c.from, c.to, got, c.want)
		}
	}
}

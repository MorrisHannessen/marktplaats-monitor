package guard

import (
	"testing"

	"marktplaats-monitor/internal/buyer"
)

func TestAIDetectors(t *testing.T) {
	for _, text := range []string{"Ik ben geen bot hoor", "Nee, ik ben een echt persoon", "Geen AI, haha", "I'm not a bot"} {
		if !DeniesAI(text) {
			t.Errorf("not a denial: %q", text)
		}
	}
	for _, text := range []string{"Hoi, is hij er nog?", "Ik ben zaterdag in de buurt", "Wat een mooie computer"} {
		if DeniesAI(text) {
			t.Errorf("a denial: %q", text)
		}
	}
	for _, text := range []string{"Ben je een bot?", "Praat ik met een mens?", "Is dit automatisch?", "are you a bot"} {
		if !AsksIfAI(text) {
			t.Errorf("not a question about AI: %q", text)
		}
	}
	if AsksIfAI("Ben je zaterdag thuis?") {
		t.Error("an ordinary question")
	}
}

// A message that denies being an AI, or a seller asking, goes to the user as
// a question that holds no step: a yes can't send the denial (#71, #83).
func TestCheckAI(t *testing.T) {
	r := Check(input(), Proposal{Tool: SendMessage, Text: "Ik ben geen bot hoor, wil je €250?"})
	if r.Step != nil || r.Question == nil || r.Question.Kind != buyer.AboutUnclear || len(r.Question.Step.Send) != 0 {
		t.Fatalf("a denial: %+v", r)
	}
	in := input()
	in.SellerAsksAI = true
	r = Check(in, Proposal{Tool: SendMessage, Text: "Hoi, zou je €250 willen doen?"})
	if r.Step != nil || r.Question == nil || r.Question.Kind != buyer.AboutUnclear || len(r.Question.Step.Send) != 0 {
		t.Fatalf("a seller asking: %+v", r)
	}
}

// A bid past what the spend caps leave asks the user, with the money marked.
func TestCheckSpendRoom(t *testing.T) {
	in := input()
	in.SpendRoom = ptr(int64(20000))
	r := Check(in, Proposal{Tool: PlaceBid, AmountCents: 25000})
	if r.Step != nil || r.Question == nil || !r.Question.SpendsMoney {
		t.Fatalf("a bid past the room: %+v", r)
	}
	if r := Check(in, Proposal{Tool: PlaceBid, AmountCents: 20000}); r.Step == nil {
		t.Fatalf("a bid within the room: %+v", r)
	}
}

package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/ai"
	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/buyer/agent"
	"marktplaats-monitor/internal/buyer/guard"
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/store"
)

// agentMem is AgentStore in memory.
type agentMem struct {
	mu          sync.Mutex
	failUsage   error
	usage       store.NegotiationUsage
	outcomes    []store.UsageOutcome
	pausedUntil time.Time
	pauses      []error
	clears      int
}

func (m *agentMem) BuyerPause(context.Context) (time.Time, string, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pausedUntil, "", "", nil
}

func (m *agentMem) PauseBuyer(_ context.Context, _, until time.Time, reason error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pauses = append(m.pauses, reason)
	if until.After(m.pausedUntil) {
		m.pausedUntil = until
	}
	return nil
}

func (m *agentMem) ClearBuyerPause(context.Context, time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.clears++
	m.pausedUntil = time.Time{}
	return nil
}

func (m *agentMem) NegotiationAIUsage(context.Context, string) (store.NegotiationUsage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.usage, nil
}

func (m *agentMem) AddNegotiationUsage(_ context.Context, _ string, c ai.Cost, o store.UsageOutcome) (store.NegotiationUsage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failUsage != nil {
		return store.NegotiationUsage{}, m.failUsage
	}
	m.outcomes = append(m.outcomes, o)
	m.usage.Calls += int(c.Calls)
	m.usage.CostMicroUSD += c.MicroUSD
	switch o {
	case store.UsageFailed:
		m.usage.Errors++
	case store.UsageStep:
		m.usage.Steps++
		m.usage.Errors = 0
	case store.UsageReset:
		m.usage.Errors = 0
	}
	return m.usage, nil
}

type clean struct{}

func (clean) Product(context.Context, agent.Situation) (Product, bool, error) {
	return Product{Scam: guard.Scam{Known: true, Level: "none", Percent: 3}}, true, nil
}

type reply struct {
	status int
	body   string
}

// agentWith is an Agent on a fake OpenAI answering with replies in turn (the
// last one again when they run out), and a daily budget.
func agentWith(t *testing.T, daily int64, replies ...reply) (*Agent, *agentMem, *mem, *int) {
	t.Helper()
	var mu sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		rep := replies[min(n, len(replies)-1)]
		n++
		mu.Unlock()
		w.WriteHeader(rep.status)
		_, _ = io.WriteString(w, rep.body)
	}))
	t.Cleanup(srv.Close)
	keys := &mem{}
	model := &Model{
		Client: &ai.Client{HTTP: srv.Client(), Base: srv.URL, Keys: keys, Prices: map[string]ai.Price{DefaultModel: {InputPerM: 0.10, OutputPerM: 0.50}}, RetryWait: time.Millisecond},
		Budget: &ai.Budget{Purpose: ai.PurposeBuyer, Daily: daily, Store: keys, Now: func() time.Time { return agentNow }},
		Model:  DefaultModel,
	}
	st := &agentMem{}
	return &Agent{Model: model, Store: st, Products: clean{}}, st, keys, &n
}

var agentNow = time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)

func situation() agent.Situation {
	r := config.DefaultBuyRules()
	r.Version = 1
	r.Mode = config.BuyModeAuto
	r.Price.MaxCents = ptr(int64(30000))
	return agent.Situation{
		Now:         agentNow,
		Claim:       store.ClaimedNegotiation{ID: "n1", ClaimID: "c1"},
		Negotiation: store.Negotiation{State: buyer.Negotiating, AskingCents: ptr(int64(40000)), PriceType: "FIXED"},
		Rules:       r,
		Listing:     agent.Listing{Status: agent.ListingOpen},
		Thread: []store.Event{
			{Seq: 1, Kind: "message_out", Actor: "ai", Body: "Hoi, zou je €250 doen?"},
			{Seq: 2, Kind: "message_in", Actor: "seller", Body: "Voor 280 is hij van jou"},
		},
	}
}

var good = reply{200, answer(call("send_message", `{"text":"Zou €270 ook kunnen?","reason":"tegenbod"}`))}

func TestDecideStep(t *testing.T) {
	a, st, _, _ := agentWith(t, 1_000_000, good)
	st.pausedUntil = agentNow.Add(-time.Minute)
	d, err := a.Decide(t.Context(), situation())
	if err != nil || d.Step == nil || len(d.Step.Send) != 1 {
		t.Fatalf("decision %+v %+v, %v", d, d.Question, err)
	}
	if d.Usage.CostMicroUSD <= 0 || st.usage.Steps != 1 || st.usage.Calls != 1 || st.usage.CostMicroUSD != d.Usage.CostMicroUSD {
		t.Fatalf("usage %+v, counted %+v", d.Usage, st.usage)
	}
	if st.clears != 1 {
		t.Fatal("a good call doesn't clear the buyer's pause")
	}
}

func TestDecideFailures(t *testing.T) {
	cases := []struct {
		name      string
		rep       reply
		wantErr   bool
		wantWait  bool
		wantPause error
		outcome   store.UsageOutcome
	}{
		// This negotiation's own failures: an error, counted, no pause. An
		// answer that isn't one valid call asks at once (TestDecideBadAnswerAsks).
		{"refused request", reply{400, `{"error":{"code":"invalid_request_error"}}`}, true, false, nil, store.UsageFailed},
		{"too large", reply{413, `{"error":{"code":"too_large"}}`}, true, false, nil, store.UsageFailed},
		// The AI's failures: a wait and a pause for every negotiation.
		{"spend limit", reply{429, `{"error":{"code":"insufficient_quota"}}`}, false, true, ai.ErrSpendLimit, 0},
		{"bad key", reply{401, `{"error":{"code":"invalid_api_key"}}`}, false, true, ai.ErrBadKey, 0},
		{"down", reply{500, `{"error":{"code":"server_error"}}`}, false, true, nil, store.UsageOther},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, st, _, _ := agentWith(t, 1_000_000, c.rep)
			d, err := a.Decide(t.Context(), situation())
			if (err != nil) != c.wantErr || (d.Wait != nil) != c.wantWait {
				t.Fatalf("decision %+v, err %v", d, err)
			}
			if c.wantErr && len(st.pauses) != 0 {
				t.Fatalf("a negotiation's failure paused the buyer: %v", st.pauses)
			}
			if c.wantWait && len(st.pauses) != 1 {
				t.Fatalf("pauses %v", st.pauses)
			}
			if c.wantPause != nil && !errors.Is(st.pauses[0], c.wantPause) {
				t.Fatalf("paused for %v, want %v", st.pauses[0], c.wantPause)
			}
			if c.outcome != 0 && (len(st.outcomes) != 1 || st.outcomes[0] != c.outcome) {
				t.Fatalf("outcomes %v, want %v", st.outcomes, c.outcome)
			}
			if c.name == "down" && (st.usage.Calls != 2 || d.Usage.CostMicroUSD <= 0) {
				t.Fatalf("two billed attempts aren't counted: %+v %+v", st.usage, d.Usage)
			}
		})
	}
}

// An answer that isn't one valid call does nothing and asks the user at once
// (#83, fail closed): no step, no error, the call counted as failed.
func TestDecideBadAnswerAsks(t *testing.T) {
	a, st, _, n := agentWith(t, 1_000_000, reply{200, answer()})
	d, err := a.Decide(t.Context(), situation())
	if err != nil || d.Step != nil || d.Question == nil || d.Question.Kind != buyer.AboutUnclear || *n != 1 {
		t.Fatalf("decision %+v, %v, %d calls", d, err, *n)
	}
	if len(st.pauses) != 0 || len(st.outcomes) != 1 || st.outcomes[0] != store.UsageFailed {
		t.Fatalf("pauses %v, outcomes %v", st.pauses, st.outcomes)
	}
}

func TestDecideErrorsAskThenReset(t *testing.T) {
	// Three refused requests in a row, then the gate asks the user. The count
	// starts again only when the question is stored (store.Ask): until then
	// the gate asks again, and makes no call.
	refused := reply{400, `{"error":{"code":"invalid_request_error"}}`}
	a, st, _, n := agentWith(t, 1_000_000, refused, refused, refused, good)
	for i := range buyer.MaxAIErrorsInRow {
		if _, err := a.Decide(t.Context(), situation()); err == nil {
			t.Fatalf("refused request %d isn't an error", i)
		}
	}
	d, err := a.Decide(t.Context(), situation())
	if err != nil || d.Question == nil || d.Question.Kind != buyer.AboutUnclear || *n != buyer.MaxAIErrorsInRow {
		t.Fatalf("after %d errors: %+v, %v, %d calls", buyer.MaxAIErrorsInRow, d, err, *n)
	}
	if d, err := a.Decide(t.Context(), situation()); err != nil || d.Question == nil || *n != buyer.MaxAIErrorsInRow {
		t.Fatalf("a question not stored isn't asked again: %+v, %v, %d calls", d, err, *n)
	}
	st.usage.Errors = 0 // store.Ask stored the question
	if d, err := a.Decide(t.Context(), situation()); err != nil || d.Step == nil {
		t.Fatalf("after the reset: %+v, %v", d, err)
	}
}

func TestDecideBudgetFull(t *testing.T) {
	// Spent up to the last cent: no call, and the buyer pauses for its budget
	// until the day ends.
	a, st, keys, n := agentWith(t, 1_000_000, good)
	keys.usage.Cost = 999_999
	d, err := a.Decide(t.Context(), situation())
	if err != nil || d.Wait == nil || *n != 0 {
		t.Fatalf("decision %+v, %v, %d calls", d, err, *n)
	}
	var budgetErr *ai.BudgetError
	if len(st.pauses) != 1 || !errors.As(st.pauses[0], &budgetErr) || !st.pausedUntil.Equal(ai.DayEnd(ai.Day(agentNow))) {
		t.Fatalf("pauses %v until %v", st.pauses, st.pausedUntil)
	}
	// Room held only by calls in flight: no pause, and a look again soon.
	a, st, keys, _ = agentWith(t, 1_000_000, good)
	keys.usage.Reserved = 999_999
	if d, _ := a.Decide(t.Context(), situation()); d.Wait == nil || len(st.pauses) != 0 || !d.Wait.Until.Equal(agentNow.Add(failPause)) {
		t.Fatalf("in-flight room: %+v, pauses %v", d.Wait, st.pauses)
	}
}

func TestDecideWaitSoonest(t *testing.T) {
	// A pause that ends in seconds still waits agent.MinNext.
	a, st, _, n := agentWith(t, 1_000_000, good)
	st.pausedUntil = agentNow.Add(10 * time.Second)
	d, err := a.Decide(t.Context(), situation())
	if err != nil || d.Wait == nil || !d.Wait.Until.Equal(agentNow.Add(agent.MinNext)) || *n != 0 {
		t.Fatalf("decision %+v, %v, %d calls", d.Wait, err, *n)
	}
}

func TestDecideCostCap(t *testing.T) {
	// The cap counts the next call: just under it, but not with one more.
	a, st, _, n := agentWith(t, 1_000_000, good)
	p, _, _ := clean{}.Product(t.Context(), situation())
	in := input(situation(), p)
	f := facts(situation(), p, &in)
	most, err := a.Model.Most(f)
	if err != nil || most <= 0 {
		t.Fatalf("most %d, %v", most, err)
	}
	// The next call can be sent twice (ai.MaxAttempts), each billed.
	st.usage.CostMicroUSD = buyer.MaxNegotiationCostMicroUSD - most*ai.MaxAttempts + 1
	d, err := a.Decide(t.Context(), situation())
	if err != nil || d.Step == nil || d.Step.To != buyer.Stopped || *n != 0 {
		t.Fatalf("over the cap with the next call and its retry: %+v, %v, %d calls", d, err, *n)
	}
	st.usage.CostMicroUSD = buyer.MaxNegotiationCostMicroUSD - most*ai.MaxAttempts
	if d, err := a.Decide(t.Context(), situation()); err != nil || d.Step == nil || d.Step.To == buyer.Stopped || *n != 1 {
		t.Fatalf("at the cap with room for both: %+v, %v, %d calls", d, err, *n)
	}
}

func TestDecideUsageNotCounted(t *testing.T) {
	// A paid step whose cost can't be counted isn't taken: the caps read it.
	a, st, _, _ := agentWith(t, 1_000_000, good)
	st.failUsage = errors.New("database down")
	d, err := a.Decide(t.Context(), situation())
	if err == nil || d.Step != nil || d.Question != nil || d.Usage.CostMicroUSD <= 0 {
		t.Fatalf("decision %+v, %v", d, err)
	}
}

func TestDecideSellerAsks(t *testing.T) {
	// The seller wants a Tikkie and the model just agrees: the user decides,
	// and nothing is held to send.
	a, _, _, _ := agentWith(t, 1_000_000, reply{200, answer(call("send_message", `{"text":"Oké, prima","reason":"akkoord"}`))})
	s := situation()
	s.Thread = append(s.Thread, store.Event{Seq: 3, Kind: "message_in", Actor: "seller", Body: "Stuur maar een Tikkie"})
	d, err := a.Decide(t.Context(), s)
	if err != nil || d.Question == nil || d.Question.Kind != buyer.AboutLeaving || len(d.Question.Step.Send) != 0 {
		t.Fatalf("decision %+v %+v, %v", d, d.Question, err)
	}
	// After the user spoke, the old request no longer blocks.
	s.Thread = append(s.Thread, store.Event{Seq: 4, Kind: "answer", Actor: "user", Body: "doe maar via Marktplaats"})
	if d, err := a.Decide(t.Context(), s); err != nil || d.Step == nil {
		t.Fatalf("after the answer: %+v, %v", d, err)
	}
}

func TestTimeoutsInsideTheClaim(t *testing.T) {
	if CallTimeout >= 2*time.Minute || AttemptTimeout*ai.MaxAttempts > CallTimeout {
		t.Fatalf("CallTimeout %s, AttemptTimeout %s: a call must end inside the 2-minute claim", CallTimeout, AttemptTimeout)
	}
}

// The seller's address never goes to the model: not in the thread, and not
// as the stored pickup place, which the detectors may no longer see as one
// once the words around it are gone. The placeholder maps back in Go.
func TestFactsHidePickupPlace(t *testing.T) {
	s := situation()
	s.Negotiation.State = buyer.PickupPlanned
	s.Negotiation.Pickup = &store.PickupView{AtMS: agentNow.Add(26 * time.Hour).UnixMilli(), Place: "Lange Voorhout 12", SellerName: "Jan"}
	s.Thread = append(s.Thread, store.Event{Seq: 3, Kind: "message_in", Actor: "seller", Body: "Ophalen aan de Lange Voorhout 12, morgen om 14:00"})
	in := input(s, Product{})
	f := facts(s, Product{}, &in)
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "Voorhout") {
		t.Fatalf("the address reaches the model: %s", b)
	}
	if f.Pickup == nil || !strings.HasPrefix(f.Pickup.Place, "<ADDRESS ") || in.Places[f.Pickup.Place] != "Lange Voorhout 12" {
		t.Fatalf("pickup %+v, places %v", f.Pickup, in.Places)
	}
}

// The account's own phone number and address (#151) go to the guard, never
// to the model.
func TestOwnDetailsGuardOnly(t *testing.T) {
	s := situation()
	s.Account.Phone, s.Account.Street, s.Account.Postcode = "06 12345678", "Lange Voorhout 12", "2514 EA"
	// Also in the thread, as the generic patterns miss it: lower case.
	s.Thread = append(s.Thread, store.Event{Seq: 3, Kind: "message_in", Actor: "seller", Body: "Kom je naar lange voorhout 12? Of bel 0612345678"})
	in := input(s, Product{})
	if !slices.Equal(in.Own, []string{"612345678", "Lange Voorhout 12", "2514 EA"}) {
		t.Fatalf("own %v", in.Own)
	}
	b, err := json.Marshal(facts(s, Product{}, &in))
	if err != nil {
		t.Fatal(err)
	}
	for _, own := range []string{"12345678", "Voorhout", "2514"} {
		if strings.Contains(string(b), own) {
			t.Fatalf("%s reaches the model: %s", own, b)
		}
	}
	for _, text := range []string{"Ik woon op Lange Voorhout 12", "Bel me: +31 6 1234 5678", "Postcode 2514EA"} {
		if r := guard.Check(in, guard.Proposal{Tool: guard.SendMessage, Text: text}); r.Step != nil {
			t.Errorf("%q goes out without a yes", text)
		}
	}
}

// #6 of the final review: a wait or a failed call after the seller wrote
// doesn't count as having answered them.
func TestNewSinceUs(t *testing.T) {
	s := situation()
	s.Thread = append(s.Thread, store.Event{Seq: 3, Kind: "reason", Actor: "ai", Reason: "geen bruikbaar antwoord"})
	if !newSinceUs(s) {
		t.Fatal("a reason after the seller's message hides it")
	}
	s.Thread = append(s.Thread, store.Event{Seq: 4, Kind: "message_out", Actor: "ai", Body: "Tot dan"})
	if newSinceUs(s) {
		t.Fatal("our message answered it")
	}
	s.Thread = append(s.Thread, store.Event{Seq: 5, Kind: "pickup_reminder", Actor: "app"})
	if newSinceUs(s) {
		t.Fatal("the app's reminder is news for the model")
	}
}

// #133: an ended listing ends the negotiation without a call.
func TestDecideListingEnded(t *testing.T) {
	for _, status := range []agent.ListingStatus{agent.ListingSold, agent.ListingGone} {
		a, _, _, calls := agentWith(t, 1_000_000, good)
		s := situation()
		s.Listing.Status = status
		d, err := a.Decide(t.Context(), s)
		if err != nil || d.Step == nil || d.Step.To != buyer.Lost || *calls != 0 {
			t.Fatalf("%s: %+v, %d calls, %v", status, d, *calls, err)
		}
	}
}

// #131: accept may agree to the asking price as it is now and the prices in
// the seller's newest message naming one; on a fixed price never above
// what the seller asks now.
func TestInputPrices(t *testing.T) {
	s := situation()
	s.Thread = append(s.Thread,
		store.Event{Seq: 3, Kind: "message_out", Actor: "ai", Body: "Zou €270 kunnen?"},
		store.Event{Seq: 4, Kind: "message_in", Actor: "seller", Body: "Iemand bood 320, voor €320 is hij van jou"},
		store.Event{Seq: 5, Kind: "message_in", Actor: "seller", Body: "Laat maar weten"},
	)
	in := input(s, Product{})
	if !slices.Equal(in.PriceSaid, []int64{40000, 32000}) || in.AcceptCap == nil || *in.AcceptCap != 32000 {
		t.Fatalf("prices %v, cap %v", in.PriceSaid, in.AcceptCap)
	}
	// The listing's price dropped since the negotiation began: that counts.
	s.Listing.AskingCents = ptr(int64(30000))
	in = input(s, Product{})
	if !slices.Equal(in.PriceSaid, []int64{30000, 32000}) || *in.AcceptCap != 30000 {
		t.Fatalf("dropped: prices %v, cap %v", in.PriceSaid, *in.AcceptCap)
	}
	// A number with a unit is no price.
	s.Thread = append(s.Thread, store.Event{Seq: 6, Kind: "message_in", Actor: "seller", Body: "Hij heeft 128 GB en 2 jaar garantie"})
	if in = input(s, Product{}); *in.AcceptCap != 30000 {
		t.Fatalf("units read as a price: cap %v", *in.AcceptCap)
	}
	// On a bid listing there is no cap.
	s.Listing.PriceType = "MIN_BID"
	if in = input(s, Product{}); in.AcceptCap != nil {
		t.Fatalf("bid listing capped at %v", *in.AcceptCap)
	}
}

// A bare number far below the asking price is no cap: "na 6" is a time.
func TestInputCapSkipsSmallBareNumbers(t *testing.T) {
	s := situation()
	s.Listing.AskingCents = ptr(int64(25000))
	s.Thread = append(s.Thread, store.Event{Seq: 3, Kind: "message_in", Actor: "seller", Body: "ok 230 is goed, ophalen na 6"})
	if in := input(s, Product{}); in.AcceptCap == nil || *in.AcceptCap != 23000 {
		t.Fatalf("cap %v", in.AcceptCap)
	}
}

// Several prices in the seller's newest message: none is the price on offer
// (the user reads them), and the cap is the highest (#131).
func TestInputSeveralPrices(t *testing.T) {
	s := situation()
	s.Thread = append(s.Thread, store.Event{Seq: 3, Kind: "message_in", Actor: "seller", Body: "€350, verzenden €6,95"})
	in := input(s, Product{})
	if !slices.Equal(in.PriceSaid, []int64{40000}) || in.AcceptCap == nil || *in.AcceptCap != 35000 {
		t.Fatalf("prices %v, cap %v", in.PriceSaid, in.AcceptCap)
	}
	// Our offer counts until the seller names a price after it.
	s = situation()
	s.Thread = append(s.Thread, store.Event{Seq: 3, Kind: "bid_out", Actor: "ai", AmountCents: ptr(int64(26000))})
	if in := input(s, Product{}); !slices.Equal(in.OurBids, []int64{26000}) {
		t.Fatalf("our open offer: %v", in.OurBids)
	}
	s.Thread = append(s.Thread, store.Event{Seq: 4, Kind: "message_in", Actor: "seller", Body: "Nee, €290"})
	if in := input(s, Product{}); len(in.OurBids) != 0 {
		t.Fatalf("an offer the seller countered: %v", in.OurBids)
	}
}

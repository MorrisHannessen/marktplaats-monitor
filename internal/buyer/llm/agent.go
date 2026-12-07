package llm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"marktplaats-monitor/internal/ai"
	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/buyer/agent"
	"marktplaats-monitor/internal/buyer/guard"
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/store"
)

// Product is what the agent knows of the product a negotiation is about,
// beyond the claim: the scam check and the price evidence. A worker reads it
// from the watch's deals; the simulation from its script.
type Product struct {
	Scam     guard.Scam
	Evidence *FactsEvidence
	// Own are the account's phone number and address, when the app has them.
	Own []string
	// DistanceMeters is how far the listing is from the product's search
	// postcode, as Marktplaats said; nil when unknown (#81).
	DistanceMeters *int
}

// Products reads a Product. found is false when the deal isn't there (any
// more): the agent then waits, and stops after ListingGiveUp.
type Products interface {
	Product(ctx context.Context, s agent.Situation) (p Product, found bool, err error)
}

// AgentStore is what Agent needs of internal/store beyond agent.Runner's.
type AgentStore interface {
	BuyerPause(ctx context.Context) (time.Time, string, string, error)
	PauseBuyer(ctx context.Context, now, until time.Time, reason error) error
	ClearBuyerPause(ctx context.Context, now time.Time) error
	NegotiationAIUsage(ctx context.Context, id string) (store.NegotiationUsage, error)
	AddNegotiationUsage(ctx context.Context, id string, cost ai.Cost, outcome store.UsageOutcome) (store.NegotiationUsage, error)
}

// Agent is the AI buyer: it implements agent.Agent for #84's RunStep.
type Agent struct {
	Model    *Model
	Store    AgentStore
	Products Products
}

// ErrPaused is what Model.Admit returns while the buyer is paused: another
// worker paused it after this one passed the gate.
var ErrPaused = errors.New("the buyer agent is paused")

// failPause is how long a failure the agent can't place stops the buyer.
const failPause = 15 * time.Minute

// waitReasonListing marks a wait for a product that couldn't be read, so the
// next look can tell since when.
const waitReasonListing = "de advertentie is nu niet te lezen"

// Decide takes one step: the gate, then the model, then the guards. A wait
// ends agent.MinNext from now at the soonest (a pause that ends sooner, a
// budget day that ends in seconds), as RunStep refuses one sooner.
func (a *Agent) Decide(ctx context.Context, s agent.Situation) (agent.Decision, error) {
	d, err := a.decide(ctx, s)
	if d.Wait != nil && d.Wait.Until.Before(s.Now.Add(agent.MinNext)) {
		w := *d.Wait
		w.Until = s.Now.Add(agent.MinNext)
		d.Wait = &w
	}
	return d, err
}

func (a *Agent) decide(ctx context.Context, s agent.Situation) (agent.Decision, error) {
	now := s.Now
	seen := s.LastSeq()
	usage, err := a.Store.NegotiationAIUsage(ctx, s.Claim.ID)
	if err != nil {
		return agent.Decision{}, err
	}
	pausedUntil, _, _, err := a.Store.BuyerPause(ctx)
	if err != nil {
		return agent.Decision{}, err
	}
	product, found, err := a.product(ctx, s)
	if err != nil {
		found = false
		slog.Warn("buyer: product not read", "negotiation", s.Claim.ID, "error", err)
	}
	in := input(s, product)
	f := facts(s, product, &in)
	// What this call can cost at most, from the request it would send: the
	// budget's room and the negotiation's cap both count it before the call.
	most, err := a.Model.Most(f)
	if err != nil {
		return agent.Decision{}, err
	}
	room, err := a.Model.Budget.Room(ctx, most)
	if err != nil {
		return agent.Decision{}, err
	}
	before := Before{
		Now: now, RulesOK: s.Rules.Version != 0, Rules: s.Rules, State: s.Negotiation.State,
		Steps: usage.Steps, Errors: usage.Errors, CostMicroUSD: usage.CostMicroUSD, NextMicroUSD: most * ai.MaxAttempts,
		PausedUntil: pausedUntil, Room: room, BudgetDayEnd: ai.DayEnd(ai.Day(now)),
		ListingKnown: found, ListingUnreadableSince: unreadableSince(s),
		PickupSet: s.Negotiation.Pickup != nil, NewSinceUs: newSinceUs(s),
	}
	if st := s.Listing.Status; st == agent.ListingSold || st == agent.ListingGone {
		before.ListingEnded = string(st)
	}
	if g := before.Check(seen); !g.Call {
		// The unclear question after too many failures resets the count when
		// it is stored (store.Ask), so a question that isn't stored asks again.
		if g.WakeAt != nil && !room && !pausedUntil.After(now) && !a.budgetFull(ctx, now, most) {
			// Calls in flight hold the room: look again soon, not at midnight.
			at := now.Add(failPause)
			g.WakeAt = &at
		}
		return gateDecision(g, now), nil
	}

	// The account's own day (#83): reserved before the call, as the budget is.
	account := a.Model.AccountBudget(s.Claim.Account, now)
	var held ai.Reservation
	if account != nil {
		var budgetErr *ai.BudgetError
		held, err = account.Reserve(ctx, most*ai.MaxAttempts)
		if errors.As(err, &budgetErr) {
			return agent.Decision{Wait: &agent.Wait{Until: ai.DayEnd(budgetErr.Day), Reason: "het dagbudget van dit account is op"}}, nil
		}
		if err != nil {
			return agent.Decision{}, err
		}
	}
	callCtx, cancel := context.WithTimeout(ctx, CallTimeout)
	p, cost, err := a.Model.Propose(callCtx, f)
	cancel()
	if account != nil {
		if serr := account.SettleCost(ctx, held, cost); serr != nil {
			slog.Error("buyer: the account's AI cost not settled", "error", serr)
		}
	}
	outcome := store.UsageStep
	if err != nil {
		outcome = store.UsageOther
		if negotiationError(err) {
			outcome = store.UsageFailed
		}
	}
	use := agent.Usage{InputTokens: cost.InputTokens, OutputTokens: cost.OutputTokens, CostMicroUSD: cost.MicroUSD}
	if cost.Calls > 0 || outcome == store.UsageFailed {
		if _, uerr := a.Store.AddNegotiationUsage(context.WithoutCancel(ctx), s.Claim.ID, cost, outcome); uerr != nil {
			// The caps read these counts: a step whose cost isn't counted
			// isn't taken. RunStep retries later.
			slog.Error("buyer: AI cost not counted", "negotiation", s.Claim.ID, "error", uerr)
			return agent.Decision{Usage: use}, fmt.Errorf("count the AI's cost: %w", uerr)
		}
	}
	if err != nil {
		d, derr := a.failed(ctx, now, err, most)
		d.Usage = use
		return d, derr
	}
	if cerr := a.Store.ClearBuyerPause(ctx, now); cerr != nil {
		slog.Warn("buyer: pause not cleared", "error", cerr)
	}
	d := decision(guard.Check(in, p), now)
	d.Usage = use
	return d, nil
}

// negotiationError reports a failure of this negotiation, not of the AI: an
// answer that isn't one valid call, or a request OpenAI refused for what it
// holds (400, 409, 413, 422, a thread too long). It counts towards asking
// the user, and pauses no other negotiation.
func negotiationError(err error) bool {
	if errors.Is(err, ErrAnswer) {
		return true
	}
	var apiErr *ai.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Status {
		case 400, 409, 413, 415, 422:
			return true
		}
	}
	return false
}

// budgetFull pauses the buyer for the budget until the day ends, when what is
// spent (not what calls in flight hold) leaves no room for one more call, a
// typical one or this one when it is smaller; then
// mm_ai_buyer_paused{reason="budget"} and its notice say so. It reports
// whether it paused: while other calls only hold the room, or a smaller call
// still fits, nothing pauses.
func (a *Agent) budgetFull(ctx context.Context, now time.Time, most int64) bool {
	need := most
	if typical, err := a.Model.Typical(); err == nil {
		need = min(need, typical)
	}
	used, err := a.Model.Budget.Today(ctx)
	if err != nil || used.Cost+need <= a.Model.Budget.Daily {
		return false
	}
	day := ai.Day(now)
	if err := a.Store.PauseBuyer(ctx, now, ai.DayEnd(day), &ai.BudgetError{Day: day, Amount: need}); err != nil {
		slog.Error("buyer: not paused", "error", err)
	}
	return true
}

// failed turns a failed call into a decision. What isn't this negotiation's
// pauses the buyer: its budget until the day ends, the key and OpenAI's limit
// until midnight (also the scam check: they share the key), the AI not
// answering 15 minutes. A negotiation's own failure is an error: RunStep
// retries it, and the gate asks the user after three in a row.
func (a *Agent) failed(ctx context.Context, now time.Time, err error, most int64) (agent.Decision, error) {
	wait := func(until time.Time, reason string) (agent.Decision, error) {
		return agent.Decision{Wait: &agent.Wait{Until: until, Reason: reason}}, nil
	}
	var budgetErr *ai.BudgetError
	switch {
	case errors.Is(err, ErrAnswer):
		// An answer that isn't one valid call (#83, fail closed): the AI
		// does nothing and asks, at once.
		return agent.Decision{Question: &buyer.Question{Kind: buyer.AboutUnclear, ExpiresAt: now.Add(48 * time.Hour),
			Note: "De AI gaf geen bruikbaar antwoord. Wat wil je doen?"}}, nil
	case negotiationError(err), ctx.Err() != nil:
		return agent.Decision{}, err
	case errors.Is(err, ErrPaused):
		return wait(now.Add(failPause), "de AI van de koper staat op pauze")
	case errors.As(err, &budgetErr):
		a.budgetFull(ctx, now, most)
		return wait(ai.DayEnd(budgetErr.Day), "het dagbudget van de koper is op")
	case errors.Is(err, ai.ErrSpendLimit), errors.Is(err, ai.ErrBadKey):
		until := ai.NextMidnight(now)
		if perr := a.Store.PauseBuyer(ctx, now, until, err); perr != nil {
			slog.Error("buyer: not paused", "error", perr)
		}
		return wait(until, "OpenAI weigert de sleutel of de limiet is bereikt")
	case errors.Is(err, ai.ErrNoKey), errors.Is(err, ai.ErrKeyUnreadable), errors.Is(err, ai.ErrKeyReplaced):
		return wait(now.Add(time.Hour), "er is geen bruikbare AI-sleutel")
	}
	until := now.Add(failPause)
	if perr := a.Store.PauseBuyer(ctx, now, until, err); perr != nil {
		slog.Error("buyer: not paused", "error", perr)
	}
	return wait(until, "de AI is nu niet bereikbaar")
}

func (a *Agent) product(ctx context.Context, s agent.Situation) (Product, bool, error) {
	if a.Products == nil {
		return Product{}, false, nil
	}
	return a.Products.Product(ctx, s)
}

// gateDecision turns the gate's no into a decision RunStep can apply.
func gateDecision(g Gate, now time.Time) agent.Decision {
	switch {
	case g.Stop != nil:
		return agent.Decision{Step: g.Stop}
	case g.Ask != nil:
		return agent.Decision{Question: g.Ask}
	case g.WakeAt != nil:
		return agent.Decision{Wait: &agent.Wait{Until: *g.WakeAt, Reason: g.Reason}}
	}
	// Nothing to do in this state: look again after the longest wait.
	return agent.Decision{Wait: &agent.Wait{Until: now.Add(buyer.MaxWaitOn), Reason: g.Reason}}
}

// decision turns the guards' result into a decision.
func decision(r guard.Result, now time.Time) agent.Decision {
	switch {
	case r.Step != nil:
		return agent.Decision{Step: r.Step}
	case r.Question != nil:
		return agent.Decision{Question: r.Question}
	}
	until := r.WaitUntil
	if !until.After(now) {
		until = now.Add(time.Hour)
	}
	return agent.Decision{Wait: &agent.Wait{Until: until, Reason: "de AI wacht"}}
}

// newSinceUs reports that the seller or the user did something after the
// agent's own last word: then there is something to answer.
func newSinceUs(s agent.Situation) bool {
	for i := len(s.Thread) - 1; i >= 0; i-- {
		e := s.Thread[i]
		switch e.Actor {
		case "seller", "user":
			return true
		case "ai":
			// Only what answered: a wait or a failed call (a reason) didn't
			// handle what came before it.
			switch e.Kind {
			case "message_out", "bid_out", "bid_withdrawn", "pickup", "question", "state":
				return false
			}
		}
	}
	return true
}

// unreadableSince is when the trailing run of "can't read the listing" waits
// began; zero when the last wait isn't one.
func unreadableSince(s agent.Situation) time.Time {
	var since time.Time
	for i := len(s.Thread) - 1; i >= 0; i-- {
		e := s.Thread[i]
		if e.Kind != "reason" {
			continue
		}
		if e.Reason != waitReasonListing {
			break
		}
		since = time.UnixMilli(e.AtMS)
	}
	return since
}

// input is what the guards decide on, from the situation and the product.
func input(s agent.Situation, p Product) guard.Input {
	in := guard.Input{
		Rules: s.Rules, State: s.Negotiation.State, SeenSeq: s.LastSeq(), Now: s.Now, Scam: p.Scam, Own: append(slices.Clone(p.Own), s.Account.Own()...),
		PickupTimes: s.Account.PickupTimes, DistanceMeters: p.DistanceMeters, DistanceOK: s.Negotiation.PickupDistanceOK,
		Listing: guard.Listing{BidListing: bidListing(s), AskingCents: askingNow(s), Status: string(s.Listing.Status)},
	}
	if s.CapsLeft != nil {
		in.SpendRoom = s.CapsLeft.SpendRoom
	}
	if pk := s.Negotiation.Pickup; pk != nil {
		at := time.UnixMilli(pk.AtMS)
		in.PlannedPickup = &at
	}
	// The prices accept may agree to (#131): the asking price as it is now,
	// a bid of the seller's, and the prices in the seller's newest message
	// that names one; an older one was answered or taken back.
	asking := in.Listing.AskingCents
	if asking != nil && *asking <= 0 {
		// "Zie omschrijving", "Op te halen": no price.
		asking = nil
	}
	if asking != nil {
		in.PriceSaid = append(in.PriceSaid, *asking)
	}
	// newest: the prices the seller named last, in a bid or a message; ours:
	// the amounts of our offer since, which the seller can say yes to.
	var newest, ours []int64
	for _, e := range s.Thread {
		// What the seller asked since we, or the user, last spoke.
		switch {
		case e.Kind == "message_out" || e.Kind == "bid_out" || e.Kind == "answer":
			// Only an answer, or our next message, settles it: not the user's
			// "Lukt niet" or "Niet gelukt".
			in.SellerAsks, in.SellerAsksAI, in.SellerText = "", false, ""
		case e.Actor == "seller" && e.Kind == "message_in":
			in.SellerText = e.Body
			if k := guard.SellerRisk(e.Body); k != "" && (in.SellerAsks == "" || k == buyer.AboutLeaving) {
				in.SellerAsks = k
			}
			in.SellerAsksAI = in.SellerAsksAI || guard.AsksIfAI(e.Body)
		}
		switch {
		case e.Actor == "seller" && e.AmountCents != nil:
			newest, ours = []int64{*e.AmountCents}, nil
		case e.Actor == "seller" && e.Kind == "message_in":
			if prices := sellerPrices(e.Body, asking); len(prices) > 0 {
				newest, ours = prices, nil
			}
		case e.Kind == "bid_out" && e.AmountCents != nil:
			ours = []int64{*e.AmountCents}
		case e.Kind == "message_out":
			if amounts := guard.Amounts(e.Body); len(amounts) > 0 {
				ours = amounts
			}
		}
	}
	// One price in the seller's newest is the one on offer; more ("€300,
	// niet €250", "nieuw €900, bieden vanaf €400") is for the user to read.
	if len(newest) == 1 {
		in.PriceSaid = append(in.PriceSaid, newest...)
	}
	in.OurBids = ours
	if strings.EqualFold(priceType(s), "FIXED") {
		// On a fixed price, never more than the seller asks now: the asking
		// price, and their newest price. Of several ("€400, verzenden
		// €6,95") the highest: the others are costs or what they refuse.
		in.AcceptCap = asking
		if len(newest) > 0 {
			if top := slices.Max(newest); in.AcceptCap == nil || top < *in.AcceptCap {
				in.AcceptCap = &top
			}
		}
	}
	return in
}

// sellerPrices are the prices in a seller's message: those next to a money
// word, or else the bare numbers that could be the price; one far below the
// asking price is a time or a count ("ophalen na 6").
func sellerPrices(body string, asking *int64) []int64 {
	prices, named := guard.PricesNamed(body)
	if !named && asking != nil {
		prices = slices.DeleteFunc(prices, func(p int64) bool { return p*2 < *asking })
	}
	slices.Sort(prices)
	return slices.Compact(prices)
}

// askingNow is the listing's asking price as it is now, when known, and
// otherwise the one copied when the negotiation started.
func askingNow(s agent.Situation) *int64 {
	if s.Listing.AskingCents != nil {
		return s.Listing.AskingCents
	}
	return s.Negotiation.AskingCents
}

func bidListing(s agent.Situation) bool { return buyer.BidPriceType(priceType(s)) }

// priceType is the listing's price type now, when known, and otherwise the
// one copied when the negotiation started.
func priceType(s agent.Situation) string {
	if s.Listing.PriceType != "" {
		return s.Listing.PriceType
	}
	return s.Negotiation.PriceType
}

// facts is what the model reads. Contact details are masked; the addresses
// in the seller's texts are numbered, and in.Places gets what they stand for,
// so confirm_pickup's place is filled in in Go (#81).
func facts(s agent.Situation, p Product, in *guard.Input) Facts {
	r := s.Rules
	m := &guard.Masker{Own: in.Own}
	maxCents := r.Price.MaxCents
	if in.Listing.BidListing && r.BidListings.MaxCents != nil {
		maxCents = r.BidListings.MaxCents
	}
	f := Facts{
		Now: s.Now, State: s.Negotiation.State,
		Listing: FactsListing{Title: m.Mask(s.Negotiation.Title, true), AskingCents: in.Listing.AskingCents, PriceType: s.Negotiation.PriceType, BidListing: in.Listing.BidListing},
		Limits: FactsLimits{MaxCents: maxCents, StepCents: r.Price.StepCents, Opening: r.Price.Opening, OpeningCents: opening(r, in.Listing.AskingCents),
			CanBid: (!in.Listing.BidListing || r.BidListings.Allowed) && !s.Negotiation.State.HasPrice(), Tone: m.Mask(r.Tone, false), FirstName: m.Mask(s.Account.FirstName, false), AskEverything: r.Mode != config.BuyModeAuto,
			PickupAllowed: r.Pickup.Allowed, PickupTimes: s.Account.PickupTimes, MaxKm: r.Pickup.MaxKm},
		PriceEvidence: p.Evidence,
		Scam:          FactsScam{Known: p.Scam.Known, Level: p.Scam.Level, Percent: p.Scam.Percent},
	}
	if s.Listing.HighestBidCents > 0 || s.Listing.BidsRead {
		if f.PriceEvidence == nil {
			f.PriceEvidence = &FactsEvidence{}
		}
		f.PriceEvidence.HighestBidCents, f.PriceEvidence.BidCount = nil, s.Listing.Bids
		if hb := s.Listing.HighestBidCents; hb > 0 {
			f.PriceEvidence.HighestBidCents = &hb
		}
	}
	if in.DistanceMeters != nil {
		km := float64(*in.DistanceMeters) / 1000
		f.Limits.DistanceKm = &km
	}
	f.Limits.DistanceOK = in.DistanceOK
	for _, e := range s.Thread {
		from := map[string]string{"seller": "seller", "ai": "us", "user": "user", "app": "app"}[e.Actor]
		switch e.Kind {
		case "message_in", "message_out", "bid_in", "bid_out", "answer", "question", "pickup", "pickup_cleared", "pickup_failed":
		default:
			continue
		}
		if from == "" || from == "app" {
			continue
		}
		f.Thread = append(f.Thread, FactsEvent{At: time.UnixMilli(e.AtMS).UTC(), From: from, Kind: e.Kind,
			UntrustedText: clipText(m.Mask(e.Body, from == "seller"), buyer.MaxText), AmountCents: e.AmountCents})
	}
	if pk := s.Negotiation.Pickup; pk != nil {
		// The stored place goes as a placeholder as a whole: once the words
		// around it are gone, the detectors may no longer see it as one.
		f.Pickup = &FactsPickup{At: time.UnixMilli(pk.AtMS).In(guard.Amsterdam()).Format(PickupTimeLayout),
			SellerName: m.Mask(pk.SellerName, true)}
		if pk.Place != "" {
			f.Pickup.Place = m.Place(pk.Place)
		}
	}
	in.Places = m.Places
	if len(f.Thread) > MaxThreadEvents {
		f.Thread = f.Thread[len(f.Thread)-MaxThreadEvents:]
	}
	return f
}

func clipText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// opening is the opening bid the rules give with a percentage; nil for the
// price checker's ranges, which the model reads from the evidence.
func opening(r config.BuyRules, asking *int64) *int64 {
	if r.Price.Opening != "percent" || asking == nil || r.Price.OpeningPercent <= 0 {
		return nil
	}
	v := *asking * int64(r.Price.OpeningPercent) / 100
	return &v
}

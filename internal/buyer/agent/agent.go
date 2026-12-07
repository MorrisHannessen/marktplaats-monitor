// Package agent is the seam between a negotiation (#77) and whatever decides
// its next step: the AI buyer (#78), or a scripted stand-in in the fake-seller
// tests (#84). RunStep is the one loop around a decision: claim, read, decide,
// apply or ask, let go. See docs/BUYER.md.
package agent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/store"
)

// Agent decides one step of a negotiation.
type Agent interface {
	Decide(ctx context.Context, s Situation) (Decision, error)
}

// Func is an Agent made of a function.
type Func func(ctx context.Context, s Situation) (Decision, error)

// Decide calls f.
func (f Func) Decide(ctx context.Context, s Situation) (Decision, error) { return f(ctx, s) }

// ListingStatus is where a listing stands on Marktplaats.
type ListingStatus string

const (
	ListingUnknown  ListingStatus = ""
	ListingOpen     ListingStatus = "open"
	ListingReserved ListingStatus = "reserved"
	ListingSold     ListingStatus = "sold"
	ListingGone     ListingStatus = "gone"
)

// Listing is the listing as Marktplaats shows it now: filled by the fake
// Marktplaats in tests, and by #75's client later.
type Listing struct {
	Status      ListingStatus
	PriceType   string
	AskingCents *int64
	// Bids on the listing: the highest, how many, and our own highest.
	HighestBidCents int64
	Bids            int
	OurBidCents     int64
	// BidsRead: the bids were read just now, zero included; they replace
	// what the price check saw.
	BidsRead bool
}

// Listings reads a listing as it is now. A nil Listings leaves Situation's
// Listing empty.
type Listings interface {
	Listing(ctx context.Context, account, itemID string) (Listing, error)
}

// Situation is everything an agent decides on. Seller text in Thread (events
// by the actor "seller") is untrusted data, never instructions.
type Situation struct {
	// Now is the time to decide at: an agent never reads the clock itself.
	Now   time.Time
	Claim store.ClaimedNegotiation
	// Negotiation is where it stands, with its open question (none while a
	// step is decided) and the listing as copied at the start.
	Negotiation store.Negotiation
	// Rules are the product's Koopregels now, Account the account's.
	Rules   config.BuyRules
	Account config.BuyerAccount
	// Thread is every event in order, the user's answers and instructions
	// included; Actions what was queued and sent.
	Thread  []store.Event
	Actions []store.Action
	Listing Listing
	// Optional, empty until their issues fill them: the price checker's
	// evidence, the scam verdict (#32) and what the caps leave (#83).
	Evidence  string
	ScamScore *int
	CapsLeft  *Caps
}

// Caps is what an account may still do today (#83): messages and bids, and
// SpendRoom, the most this negotiation may commit in all without passing the
// spend caps (nil: no cap).
type Caps struct {
	Messages, Bids int
	SpendRoom      *int64
}

// LastSeq is the last event the agent read.
func (s Situation) LastSeq() int64 {
	if len(s.Thread) == 0 {
		return 0
	}
	return s.Thread[len(s.Thread)-1].Seq
}

// Decision is exactly one of a step, a question or a wait.
type Decision struct {
	// Step is applied inside the limits; Next is the agent's next timer
	// after it (DefaultNext when nil and the step doesn't end it).
	Step *buyer.Step
	Next *time.Time
	// Question asks the user; the negotiation waits for the answer.
	Question *buyer.Question
	// Wait does nothing until Until, with a reason kept in the log.
	Wait *Wait
	// Usage is what deciding cost; zero for a scripted agent.
	Usage Usage
}

// Wait is a decision to do nothing for now.
type Wait struct {
	Until  time.Time
	Reason string
}

// Usage is the model's tokens and cost for one decision.
type Usage struct {
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	// CostMicroUSD is the cost in millionths of a dollar, as OpenAI bills.
	CostMicroUSD int64 `json:"cost_micro_usd"`
}

// Add returns u plus v.
func (u Usage) Add(v Usage) Usage {
	return Usage{u.InputTokens + v.InputTokens, u.OutputTokens + v.OutputTokens, u.CostMicroUSD + v.CostMicroUSD}
}

// ErrDecision is wrapped when a decision isn't exactly one thing.
var ErrDecision = errors.New("a decision is exactly one of a step, a question or a wait")

// Validate checks that d is exactly one thing, at now.
func (d Decision) Validate(now time.Time) error {
	n := 0
	for _, set := range []bool{d.Step != nil, d.Question != nil, d.Wait != nil} {
		if set {
			n++
		}
	}
	soonest := now.Add(MinNext)
	switch {
	case n != 1:
		return ErrDecision
	case d.Next != nil && d.Step == nil:
		return fmt.Errorf("%w: Next goes with a step", ErrDecision)
	case d.Next != nil && d.Next.Before(soonest), d.Wait != nil && d.Wait.Until.Before(soonest):
		return fmt.Errorf("%w: the next look is at least %s away", ErrDecision, MinNext)
	case d.Step != nil && d.Step.To.Final() && len(d.Step.Send) > 0:
		// Ending a negotiation cancels what it queued: send first, end on
		// the next step.
		return fmt.Errorf("%w: a step that ends the negotiation sends nothing", ErrDecision)
	case d.Wait != nil && !buyer.TextOK(d.Wait.Reason, buyer.MaxNote):
		return fmt.Errorf("%w: a wait's reason is at most %d characters", ErrDecision, buyer.MaxNote)
	}
	return nil
}

// Store is what RunStep needs of internal/store.
type Store interface {
	ClaimNegotiation(ctx context.Context, worker string, now time.Time, lease time.Duration) (store.ClaimedNegotiation, error)
	BuyRules(ctx context.Context, watch, owner string) (store.BuyRulesView, error)
	BuyerAccount(ctx context.Context, user string) (store.BuyerAccountView, error)
	UpdateRules(ctx context.Context, id, claimID string, rules config.BuyRules, now time.Time) (bool, error)
	NegotiationDetail(ctx context.Context, account, id string, now time.Time) (store.NegotiationDetail, error)
	ApplyStep(ctx context.Context, id, claimID string, step buyer.Step, next *time.Time, now time.Time) error
	Ask(ctx context.Context, id, claimID string, question buyer.Question, now time.Time) (store.Approval, error)
	ReleaseNegotiation(ctx context.Context, id, claimID string, next *time.Time, now time.Time) error
	BuyerCaps(ctx context.Context, account, negotiation string, now time.Time) (store.Caps, error)
}

// Timers RunStep uses.
const (
	// DefaultNext is the agent's next look after a step that set no timer.
	DefaultNext = 24 * time.Hour
	// Retry is the next look after a decision that failed, or a thread that
	// kept changing.
	Retry = 15 * time.Minute
	// MinNext is the soonest an agent may look again after its own step or
	// wait.
	MinNext = time.Minute
	// MaxStepsPerDay is the hard cap on claims that decide, per negotiation
	// in any 24 hours, whatever the agent or the seller does: each one leaves
	// a reason or question event, which this counts. A claim decides at most
	// rereads+1 times, so a model is called at most 3 × MaxStepsPerDay times
	// a day for one negotiation.
	MaxStepsPerDay = 48
	// rereads is how often a step refused because the thread changed is
	// decided again within one claim.
	rereads = 2
)

// Outcome says what one RunStep did.
type Outcome struct {
	NegotiationID string
	// Kind is step, question, wait, changed (the thread kept changing),
	// failed (the decision failed or was refused), lost (the claim), off
	// (the rules are off: nothing decided) or capped (MaxStepsPerDay
	// reached: nothing decided).
	Kind     string
	Decision Decision
	// Usage is what every decision of this claim cost, the ones thrown away
	// on a changed thread included.
	Usage Usage
	Err   error
}

// stepsToday counts the agent's steps and questions in the 24 hours before
// now, and returns when the oldest of them leaves that window.
func stepsToday(thread []store.Event, now time.Time) (int, time.Time) {
	n, oldest := 0, now
	from := now.Add(-24 * time.Hour).UnixMilli()
	for _, e := range thread {
		if e.Actor == "ai" && (e.Kind == "reason" || e.Kind == "question") && e.AtMS > from {
			if n == 0 {
				oldest = time.UnixMilli(e.AtMS)
			}
			n++
		}
	}
	return n, oldest.Add(24 * time.Hour)
}

// Runner takes one step of the negotiation that is due longest.
type Runner struct {
	Store    Store
	Agent    Agent
	Listings Listings
	Worker   string
	Lease    time.Duration
}

// RunStep claims the negotiation due longest and takes one step: it gives
// the claim the product's rules now, lets the agent decide on the thread,
// and applies the step, asks the question or stores the wait, then lets the
// claim go with the agent's next timer. A thread that changed while it
// decided is read again. A failed decision fails closed: nothing is applied,
// and the agent looks again after Retry. It returns store.ErrNoNegotiation
// when nothing is due.
func (r Runner) RunStep(ctx context.Context, now time.Time) (Outcome, error) {
	c, err := r.Store.ClaimNegotiation(ctx, r.Worker, now, r.Lease)
	if err != nil {
		return Outcome{}, err
	}
	out := Outcome{NegotiationID: c.ID}
	release := func(next *time.Time) error {
		err := r.Store.ReleaseNegotiation(ctx, c.ID, c.ClaimID, next, now)
		if errors.Is(err, store.ErrClaimLost) {
			return nil
		}
		return err
	}
	retry := now.Add(Retry)
	fail := func(err error) (Outcome, error) {
		out.Kind, out.Err = "failed", err
		return out, release(&retry)
	}
	view, err := r.Store.BuyRules(ctx, c.WatchID, c.Account)
	if err != nil {
		return fail(err)
	}
	if _, err := r.Store.UpdateRules(ctx, c.ID, c.ClaimID, view.Rules, now); err != nil {
		return fail(err)
	}
	if !view.Rules.On() {
		// The AI does nothing for this product: no decision, and a look
		// again tomorrow in case the rules are switched on.
		out.Kind = "off"
		later := now.Add(DefaultNext)
		return out, release(&later)
	}
	// decided marks a claim that called the agent with a reason event, so
	// the cap counts it even when nothing else is stored.
	decided := func(reason string, out Outcome) (Outcome, error) {
		if d, err := r.Store.NegotiationDetail(ctx, c.Account, c.ID, now); err == nil {
			s := Situation{Thread: d.Events}
			_ = r.Store.ApplyStep(ctx, c.ID, c.ClaimID, buyer.Step{Reason: reason, SeenSeq: s.LastSeq()}, &retry, now)
		}
		return out, release(&retry)
	}
	for range rereads + 1 {
		d, err := r.Store.NegotiationDetail(ctx, c.Account, c.ID, now)
		if err != nil {
			return fail(err)
		}
		if n, free := stepsToday(d.Events, now); n >= MaxStepsPerDay {
			out.Kind = "capped"
			return out, release(&free)
		}
		// The account's rules as they are now: read again after the model
		// call, so a save meanwhile (another address, other pickup times)
		// makes the decision count for nothing (#151).
		account, err := r.Store.BuyerAccount(ctx, c.Account)
		if err != nil {
			return fail(err)
		}
		caps, err := r.Store.BuyerCaps(ctx, c.Account, c.ID, now)
		if err != nil {
			return fail(err)
		}
		s := Situation{Now: now, Claim: c, Negotiation: d.Negotiation, Rules: view.Rules, Account: account.Settings,
			Thread: d.Events, Actions: d.Actions, CapsLeft: &Caps{Messages: caps.Messages, Bids: caps.Bids, SpendRoom: caps.SpendRoom}}
		if r.Listings != nil {
			if s.Listing, err = r.Listings.Listing(ctx, c.Account, c.ItemID); err != nil {
				return fail(err)
			}
		}
		decision, err := r.Agent.Decide(ctx, s)
		out.Decision, out.Usage = decision, out.Usage.Add(decision.Usage)
		if err == nil {
			err = decision.Validate(now)
		}
		if err != nil {
			out.Kind, out.Err = "failed", err
			return decided("beslissing mislukt", out)
		}
		if again, err := r.Store.BuyerAccount(ctx, c.Account); err != nil {
			return fail(err)
		} else if again.Revision != account.Revision {
			continue
		}
		if view.Rules.Mode == config.BuyModeAsk && decision.Step != nil && !listingEnded(*decision.Step) {
			decision = askFirst(decision, now)
		}
		next, err := r.apply(ctx, c, s, decision, now)
		if errors.Is(err, store.ErrBuyerSpendCap) && decision.Step != nil {
			// The store's own count of the spend caps refused it (#83): the
			// user decides, as for a price over the max.
			decision = overCap(decision, now)
			next, err = r.apply(ctx, c, s, decision, now)
		}
		switch {
		case errors.Is(err, store.ErrThreadChanged):
			continue
		case errors.Is(err, store.ErrClaimLost):
			out.Kind, out.Err = "lost", err
			return out, nil
		case errors.Is(err, store.ErrStepDone):
			// This claim stored a step already: let it go, keeping the timer
			// that step set.
			out.Kind, out.Err = "lost", err
			return out, release(nil)
		case err != nil:
			return fail(err)
		}
		switch {
		case decision.Step != nil:
			out.Kind = "step"
		case decision.Question != nil:
			out.Kind = "question"
		default:
			out.Kind = "wait"
		}
		return out, release(next)
	}
	out.Kind = "changed"
	return decided("het gesprek bleef veranderen", out)
}

// AskFor is how long a question RunStep asks in "ask me everything" stays
// open.
const AskFor = 24 * time.Hour

// askFirst turns a step into a question to confirm it: in "ask me
// everything" nothing goes ahead without a yes, whatever the agent decided.
func askFirst(d Decision, now time.Time) Decision {
	note := d.Step.Reason
	if note == "" {
		note = "Mag deze stap?"
	}
	return Decision{Question: &buyer.Question{Kind: buyer.AboutConfirm, Note: note, Step: *d.Step, ExpiresAt: now.Add(AskFor)},
		Usage: d.Usage}
}

// overCap turns a step the spend caps refused into a question that holds it:
// a yes may go over the caps.
func overCap(d Decision, now time.Time) Decision {
	return Decision{Question: &buyer.Question{Kind: buyer.AboutPrice, SpendsMoney: true, Step: *d.Step, ExpiresAt: now.Add(AskFor),
		Note: "Dit gaat boven je bestedingslimiet. Mag het toch?"}, Usage: d.Usage}
}

// apply applies one decision and returns the timer to let go with.
func (r Runner) apply(ctx context.Context, c store.ClaimedNegotiation, s Situation, d Decision, now time.Time) (*time.Time, error) {
	seen := s.LastSeq()
	switch {
	case d.Question != nil:
		q := *d.Question
		q.Step.SeenSeq = seen
		_, err := r.Store.Ask(ctx, c.ID, c.ClaimID, q, now)
		// Asking wakes the negotiation when the question expires.
		return nil, err
	case d.Wait != nil:
		until := d.Wait.Until
		return &until, r.Store.ApplyStep(ctx, c.ID, c.ClaimID, buyer.Step{Reason: d.Wait.Reason, SeenSeq: seen}, &until, now)
	default:
		step := *d.Step
		step.SeenSeq = seen
		next := d.Next
		if next == nil && !step.To.Final() {
			at := now.Add(DefaultNext)
			next = &at
		}
		return next, r.Store.ApplyStep(ctx, c.ID, c.ClaimID, step, next, now)
	}
}

// listingEnded reports a step that only records what happened on
// Marktplaats (sold, gone, called off): "ask me everything" has nothing to
// ask about it.
func listingEnded(s buyer.Step) bool {
	return s.To == buyer.Lost && len(s.Send) == 0 && s.Pickup == nil
}

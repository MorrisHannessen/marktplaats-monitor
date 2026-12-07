package llm

import (
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/config"
)

// Before is what the agent knows before it may call the model. Nothing in it
// costs money to find out.
type Before struct {
	Now time.Time
	// RulesOK is false when the rules couldn't be read (config.ReadBuyRules
	// failed): they count as off.
	RulesOK bool
	Rules   config.BuyRules
	State   buyer.State
	// Calls, Steps, Errors and CostMicroUSD are the negotiation's totals so far.
	Steps, Errors int
	CostMicroUSD  int64
	// NextMicroUSD is what the next call can cost at most.
	NextMicroUSD int64
	// PausedUntil is the buyer's pause (its own, or the key's); zero for none.
	PausedUntil time.Time
	// Room: the buyer's budget has room for a step today; BudgetDayEnd is when
	// the budget day ends.
	Room         bool
	BudgetDayEnd time.Time
	// ListingKnown: the product could be read; ListingUnreadableSince is when
	// it first couldn't (zero while it can).
	ListingKnown           bool
	ListingUnreadableSince time.Time
	// PickupSet: a pickup is planned (#81); NewSinceUs: the seller or the
	// user did something after the agent's last word.
	PickupSet, NewSinceUs bool
	// ListingEnded is "sold" or "gone" when the listing ended (#133), else "".
	ListingEnded string
}

// Gate is what Check says: Call the model, or don't, and then either apply
// Stop (a step that ends the negotiation), or Ask (a question with no step),
// or release with WakeAt (nil: no next wake).
type Gate struct {
	Call   bool
	Stop   *buyer.Step
	Ask    *buyer.Question
	WakeAt *time.Time
	Reason string
}

// ListingRetry is how long to wait for a product that can't be read, and
// ListingGiveUp after how long the negotiation stops for it.
const (
	ListingRetry  = time.Hour
	ListingGiveUp = 24 * time.Hour
)

// Check decides whether the model may be called; seenSeq goes on the step it
// may stop with.
func (b Before) Check(seenSeq int64) Gate {
	stop := func(reason string) Gate {
		return Gate{Stop: &buyer.Step{To: buyer.Stopped, Reason: reason, SeenSeq: seenSeq}, Reason: reason}
	}
	wake := func(at time.Time, reason string) Gate { return Gate{WakeAt: &at, Reason: reason} }
	switch {
	case !b.RulesOK:
		return stop("de koopregels zijn niet te lezen")
	case !b.Rules.On():
		return stop("de koopregels staan uit")
	case !b.State.Open() || b.State == buyer.WaitingForYou:
		return Gate{Reason: "niets te doen in deze stand"}
	case b.State != buyer.Found && b.State != buyer.Contacted && b.State != buyer.Negotiating && b.State != buyer.Agreed && b.State != buyer.PickupPlanned:
		// Ordered and later: no tools here until #82. After an agreed price
		// the agent plans the pickup (#81), talks (no bids, no new price) and
		// asks, as a seller can change it.
		return Gate{Reason: "na een bestelling doet de AI nog niets"}
	case b.ListingEnded != "" && !b.State.HasPrice():
		// Over, whatever the model would say: no call to find that out.
		reason := "advertentie verdwenen"
		if b.ListingEnded == "sold" {
			reason = "advertentie verkocht"
		}
		return Gate{Stop: &buyer.Step{To: buyer.Lost, Reason: reason, SeenSeq: seenSeq}, Reason: reason}
	case b.State == buyer.PickupPlanned && b.PickupSet && !b.NewSinceUs:
		// Planned, and nothing new: the reminder and "Gelukt?" go without the
		// model; a seller's message or the user's "lukt niet" wakes it.
		return Gate{Reason: "het ophalen staat gepland"}
	case b.Steps >= buyer.MaxAISteps:
		return stop("het maximum aantal stappen van de AI is bereikt")
	case b.CostMicroUSD >= buyer.MaxNegotiationCostMicroUSD, b.CostMicroUSD+b.NextMicroUSD > buyer.MaxNegotiationCostMicroUSD:
		return stop("het kostenlimiet van de AI voor deze onderhandeling is bereikt")
	case b.Errors >= buyer.MaxAIErrorsInRow:
		q := &buyer.Question{Kind: buyer.AboutUnclear, Note: "De AI kwam er een paar keer niet uit. Wat wil je doen?",
			ExpiresAt: b.Now.Add(48 * time.Hour), Step: buyer.Step{SeenSeq: seenSeq}}
		return Gate{Ask: q, Reason: "te vaak geen bruikbaar antwoord"}
	case b.PausedUntil.After(b.Now):
		return wake(b.PausedUntil, "de AI van de koper staat op pauze")
	case !b.Room:
		return wake(b.BudgetDayEnd, "het dagbudget van de koper is op")
	case !b.ListingKnown:
		if !b.ListingUnreadableSince.IsZero() && b.Now.Sub(b.ListingUnreadableSince) >= ListingGiveUp {
			return stop("de advertentie is al een dag niet te lezen")
		}
		return wake(b.Now.Add(ListingRetry), "de advertentie is nu niet te lezen")
	}
	return Gate{Call: true}
}

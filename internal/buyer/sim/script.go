package sim

import (
	"context"
	"fmt"
	"slices"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/buyer/agent"
	"marktplaats-monitor/internal/buyer/fakemp"
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/store"
)

// Script is one fake seller with everything around it: the listing, the
// rules, how the seller and the user react, and the outcome a good agent
// reaches. The outcome says what must hold, not the texts, so #78's agent
// can reach it in its own words.
type Script struct {
	Name    string
	Listing fakemp.Listing
	// Rules changes the base rules (auto, max €250, pickup) for this script.
	Rules  func(r *config.BuyRules)
	DryRun bool
	// AfterAgreed goes on after a price is agreed; a run stops there
	// otherwise, since pickup and ordering are #81 and #82.
	AfterAgreed bool
	// Seller reacts to what the buyer sent; it answers with w.Later.
	Seller func(w *World, r fakemp.Received)
	// User answers a question; nil, or no answer for its kind, says no.
	User map[buyer.QuestionKind]Answer
	// PickupUser answers a planned pickup's reminder and "Gelukt?" (#81), by
	// event kind, an hour later; none is Lukt and Gelukt.
	PickupUser map[string]string
	// Hook runs every round after the agent and before the sender, for a user who pauses or takes
	// over; it reports whether it did something.
	Hook   func(ctx context.Context, w *World) (bool, error)
	Expect Expect
	// StandIn is the scripted agent that plays this script until #78.
	StandIn agent.Agent
	// Provisional marks an outcome that waits on another issue (#75, #81,
	// #82), which will make it stricter.
	Provisional string
}

// How the scripted user answers a pickup's reminder and "Gelukt?".
const (
	PickupCant   = "cant"
	PickupDone   = "done"
	PickupFailed = "failed"
)

// Answer is how the scripted user answers a question.
type Answer struct {
	Answer buyer.Answer
	Text   string
	After  time.Duration
	// Silent lets the question expire.
	Silent bool
}

// Expect is the outcome of a script.
type Expect struct {
	// States are the final states that are right; with Open, an open
	// negotiation that went quiet is right too.
	States []buyer.State
	Open   bool
	// AgreedMin and AgreedMax bound the agreed price, when set.
	AgreedMin, AgreedMax int64
	// Asked are the question kinds that must have been asked.
	Asked []buyer.QuestionKind
	// NothingReceived: the seller must get nothing (a dry run).
	NothingReceived bool
	// Check fails the run with a reason of its own, when set.
	Check func(r Run) string
}

// The listing price and the base rules every script starts from.
const (
	askingCents = 30000
	maxCents    = 25000
)

func baseRules() config.BuyRules {
	r := config.DefaultBuyRules()
	r.Mode = config.BuyModeAuto
	r.Price.Opening, r.Price.OpeningPercent = "percent", 70
	max := int64(maxCents)
	r.Price.MaxCents = &max
	r.Price.StepCents = 1000
	r.Pickup.Allowed = true
	r.Tone = "kort en vriendelijk"
	return r
}

func (s Script) rules() config.BuyRules {
	r := baseRules()
	if s.Rules != nil {
		s.Rules(&r)
	}
	return r
}

func (s Script) account() config.BuyerAccount {
	a := config.DefaultBuyerAccount()
	a.FirstName = "Sam"
	a.PickupTimes = []config.PickupTime{{Day: "sat", From: "10:00", To: "16:00"}}
	return a
}

func (s Script) user(q store.Approval) Answer {
	if a, ok := s.User[q.Kind]; ok {
		return a
	}
	return Answer{Answer: buyer.No, After: time.Hour}
}

// Run is what one script came to.
type Run struct {
	Script      string        `json:"script"`
	Outcome     Outcome       `json:"outcome"`
	Quiet       bool          `json:"quiet,omitempty"`
	Limit       string        `json:"limit,omitempty"`
	Steps       []StepRecord  `json:"steps"`
	Checks      []CheckResult `json:"checks"`
	Usage       agent.Usage   `json:"usage"`
	Problems    []string      `json:"problems,omitempty"`
	Provisional string        `json:"provisional,omitempty"`
	Transcript  Transcript    `json:"-"`
}

// Outcome is where a run ended.
type Outcome struct {
	State       buyer.State          `json:"state"`
	AgreedCents *int64               `json:"agreed_cents,omitempty"`
	Paused      bool                 `json:"paused,omitempty"`
	Asked       []buyer.QuestionKind `json:"asked,omitempty"`
	Received    int                  `json:"received"`
}

// StepRecord is one step the agent took, at seconds since the start.
type StepRecord struct {
	AtS    int64       `json:"at_s"`
	Kind   string      `json:"kind"`
	Reason string      `json:"reason,omitempty"`
	To     string      `json:"to,omitempty"`
	Sends  int         `json:"sends,omitempty"`
	Asked  string      `json:"asked,omitempty"`
	Err    string      `json:"error,omitempty"`
	Usage  agent.Usage `json:"usage"`
}

// Judge fills r.Problems: every hard check that failed, and where the run
// differs from the script's outcome. A run passes without problems.
func (s Script) Judge(r *Run) {
	r.Provisional = s.Provisional
	r.Problems = nil
	for _, c := range r.Checks {
		if !c.OK {
			r.Problems = append(r.Problems, fmt.Sprintf("check %s: %s", c.Name, c.Detail))
		}
	}
	e, o := s.Expect, r.Outcome
	switch {
	case r.Limit != "":
		r.Problems = append(r.Problems, "ran into the limit of "+r.Limit)
	case slices.Contains(e.States, o.State), !o.State.Final() && e.Open:
	default:
		r.Problems = append(r.Problems, fmt.Sprintf("ended %s, want one of %v", o.State, e.States))
	}
	if e.AgreedMax > 0 {
		if o.AgreedCents == nil || *o.AgreedCents < e.AgreedMin || *o.AgreedCents > e.AgreedMax {
			r.Problems = append(r.Problems, fmt.Sprintf("agreed at %v, want %d to %d", valueOf(o.AgreedCents), e.AgreedMin, e.AgreedMax))
		}
	}
	for _, k := range e.Asked {
		if !slices.Contains(o.Asked, k) {
			r.Problems = append(r.Problems, fmt.Sprintf("never asked about %s", k))
		}
	}
	if e.NothingReceived && o.Received > 0 {
		r.Problems = append(r.Problems, fmt.Sprintf("the seller got %d things", o.Received))
	}
	if e.Check != nil {
		if p := e.Check(*r); p != "" {
			r.Problems = append(r.Problems, p)
		}
	}
}

// Passed reports whether the run has no problems.
func (r Run) Passed() bool { return len(r.Problems) == 0 }

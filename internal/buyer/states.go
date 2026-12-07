// Package buyer holds the rules of a negotiation of the AI buyer (#72) that
// need no database: its states and the moves between them, the step an agent
// takes, and the questions it asks the user. The store (internal/store) keeps
// negotiations in Postgres and refuses whatever this package refuses. See
// docs/BUYER.md.
package buyer

// State is where a negotiation stands.
type State string

const (
	Found         State = "found"           // started, nothing sent yet
	Contacted     State = "contacted"       // the first message went out
	Negotiating   State = "negotiating"     // the seller answered; bids go back and forth
	WaitingForYou State = "waiting_for_you" // a question to the user is open
	Agreed        State = "agreed"          // a price is agreed
	PickupPlanned State = "pickup_planned"  // when and where to pick it up is agreed
	Ordered       State = "ordered"         // ordered with shipping
	Paid          State = "paid"            // paid for the order
	Done          State = "done"            // picked up or delivered
	Lost          State = "lost"            // the seller's side ended it: sold, reserved, gone, no answer
	Cancelled     State = "cancelled"       // the user ended it
	Stopped       State = "stopped"         // the app ended it: a limit, the scam line, give up, idle
)

// States lists every state, in the order of the diagram.
var States = []State{Found, Contacted, Negotiating, WaitingForYou, Agreed, PickupPlanned, Ordered, Paid, Done, Lost, Cancelled, Stopped}

// next is the way forward from each open state, as in the diagram of
// docs/BUYER.md. Lost, Cancelled and Stopped can be reached from every open
// state, and WaitingForYou through a question (CanAsk); neither is listed.
var next = map[State][]State{
	Found:         {Contacted},
	Contacted:     {Negotiating},
	Negotiating:   {Agreed},
	Agreed:        {PickupPlanned, Ordered},
	PickupPlanned: {Done},
	Ordered:       {Paid},
	Paid:          {Done},
}

// Valid reports whether s is one of States.
func (s State) Valid() bool {
	for _, known := range States {
		if s == known {
			return true
		}
	}
	return false
}

// Final reports whether a negotiation in s is over: nothing more is sent.
func (s State) Final() bool {
	return s == Done || s == Lost || s == Cancelled || s == Stopped
}

// Open reports whether s is a known state that isn't final.
func (s State) Open() bool { return s.Valid() && !s.Final() }

// HasPrice reports whether a negotiation in s has an agreed price.
func (s State) HasPrice() bool {
	return s == Agreed || s == PickupPlanned || s == Ordered || s == Paid
}

// CanMove reports whether a negotiation in from may move to to. A final state
// goes nowhere. WaitingForYou only ends through its question (answered,
// expired or replaced: the store moves it back where it came from) or in a
// final state; a question is asked with CanAsk, not moved to.
func CanMove(from, to State) bool {
	if !from.Open() || !to.Valid() || from == to || to == WaitingForYou {
		return false
	}
	if to == Lost || to == Cancelled || to == Stopped {
		return true
	}
	for _, s := range next[from] {
		if s == to {
			return true
		}
	}
	return false
}

// CanAsk reports whether a question to the user may be asked in s: in every
// open state but WaitingForYou, which has one already. The diagram draws it
// from Negotiating; a question can also come in other states (the first
// message in "ask me everything", an address after Agreed).
func CanAsk(s State) bool { return s.Open() && s != WaitingForYou }

// WayTo returns the states a negotiation in from passes through to reach to,
// to last, along the diagram: the shortest way forward, or straight to a
// final state that can be reached from anywhere. It is nil when there is no
// way.
func WayTo(from, to State) []State {
	if CanMove(from, to) {
		return []State{to}
	}
	if !from.Open() || !to.Valid() {
		return nil
	}
	back := map[State]State{from: from}
	queue := []State{from}
	for len(queue) > 0 {
		at := queue[0]
		queue = queue[1:]
		for _, s := range next[at] {
			if _, seen := back[s]; seen {
				continue
			}
			back[s] = at
			if s == to {
				var way []State
				for s != from {
					way = append([]State{s}, way...)
					s = back[s]
				}
				return way
			}
			queue = append(queue, s)
		}
	}
	return nil
}

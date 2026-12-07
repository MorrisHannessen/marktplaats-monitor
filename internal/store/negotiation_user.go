package store

import (
	"context"
	"slices"
	"strings"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
)

// What the user does in a negotiation they took over (#80): write a message,
// make a bid, and record how it went (a price agreed, picked up, lost). The
// AI does none of this while the user drives.

var (
	// ErrNegotiationSend: a message without text, a bid without a valid
	// amount, or a request without a key.
	ErrNegotiationSend = i18n.E("buyer.send_invalid")
	// ErrNegotiationState: a state the user can't set, or a price that is
	// missing.
	ErrNegotiationState = i18n.E("buyer.state_invalid")
	// ErrNegotiationNotYours: the AI drives this negotiation; take it over
	// first.
	ErrNegotiationNotYours = i18n.E("buyer.not_yours")
	// ErrNegotiationPaused: the negotiation is paused; resume it first.
	ErrNegotiationPaused = i18n.E("buyer.paused")
)

// UserSend is a message or a bid the user sends in a negotiation they drive.
type UserSend struct {
	// Kind is message or bid.
	Kind        buyer.SendKind
	Text        string
	AmountCents int64
	// Key is a UUID the client makes once per send: sending again with the
	// same key (a retry) queues it once.
	Key string
}

func (in UserSend) validate() error {
	if !uuidPattern.MatchString(in.Key) || !buyer.TextOK(in.Text, buyer.MaxText) {
		return ErrNegotiationSend
	}
	switch in.Kind {
	case buyer.SendMessage:
		if strings.TrimSpace(in.Text) == "" || in.AmountCents != 0 {
			return ErrNegotiationSend
		}
	case buyer.SendBid:
		if in.AmountCents <= 0 || in.AmountCents > buyer.MaxCents {
			return ErrNegotiationSend
		}
	default:
		return ErrNegotiationSend
	}
	return nil
}

// SendAsUser queues a message or a bid as the user's, in a negotiation the
// user drives and that isn't paused. Until #75 sends it, it waits in the
// queue; in a dry run it is kept as what would have gone out.
func (s *Store) SendAsUser(ctx context.Context, account, id string, in UserSend, now time.Time) error {
	if err := in.validate(); err != nil {
		return err
	}
	return s.controlBuyer(ctx, account, id, now, func(q *db.Queries, n *db.Negotiation) error {
		if n.Driver != driverUser {
			return ErrNegotiationNotYours
		}
		if n.PausedAt != nil {
			return ErrNegotiationPaused
		}
		var amount *int64
		if in.Kind == buyer.SendBid {
			amount = &in.AmountCents
		}
		// The key counts per negotiation: the same key elsewhere is another send.
		if err := queueAction(ctx, q, n, "user:"+n.ID+":"+in.Key, in.Key, 0, in.Kind, in.Text, amount, byUser, now); err != nil {
			return err
		}
		// The user acted: it isn't idle, though nothing went out yet.
		return q.TouchNegotiation(ctx, db.TouchNegotiationParams{ID: n.ID, At: now})
	})
}

// UserStates are the states the user can set in a negotiation they drive.
// Ending it as cancelled has its own call.
var UserStates = []buyer.State{buyer.Agreed, buyer.PickupPlanned, buyer.Ordered, buyer.Paid, buyer.Done, buyer.Lost}

// ReasonPriceChanged: the user corrected the agreed price.
const ReasonPriceChanged = "price_changed"

// SetStateAsUser records how a negotiation the user drives went on: it moves
// to state to in one step, when the diagram leads there (a price agreed in
// person goes from found to agreed at once, without states nothing happened
// in). A way that passes agreed needs the price, unless one was agreed
// already; a price on a way that doesn't pass agreed is refused. Agreed again,
// with a price, corrects the agreed price while the negotiation has one.
// Lost ends it like cancel, also while paused or for an account that may no
// longer use the buyer; the others need the buyer and no pause.
func (s *Store) SetStateAsUser(ctx context.Context, account, id string, to buyer.State, agreedCents int64, now time.Time) error {
	known := false
	for _, st := range UserStates {
		known = known || st == to
	}
	if !known || agreedCents < 0 || agreedCents > buyer.MaxCents {
		return ErrNegotiationState
	}
	control := s.controlBuyer
	if to == buyer.Lost {
		control = s.control
	}
	return control(ctx, account, id, now, func(q *db.Queries, n *db.Negotiation) error {
		if n.Driver != driverUser {
			return ErrNegotiationNotYours
		}
		if n.PausedAt != nil && to != buyer.Lost {
			return ErrNegotiationPaused
		}
		from := buyer.State(n.State)
		if to == buyer.Agreed && from.HasPrice() {
			if agreedCents == 0 {
				return ErrNegotiationState
			}
			n.AgreedCents = &agreedCents
			if err := setState(ctx, q, n, now); err != nil {
				return err
			}
			return addEvent(ctx, q, n.ID, event{kind: eventState, actor: byUser, from: from, to: from, amount: &agreedCents, reason: ReasonPriceChanged}, now)
		}
		way := buyer.WayTo(from, to)
		if way == nil {
			return ErrNegotiationNotAllowed
		}
		agrees := slices.Contains(way, buyer.Agreed)
		if agreedCents > 0 && !agrees || agrees && agreedCents == 0 && n.AgreedCents == nil {
			return ErrNegotiationState
		}
		return moveTo(ctx, q, n, to, agreedCents, byUser, "", now)
	})
}

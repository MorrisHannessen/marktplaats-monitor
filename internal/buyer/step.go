package buyer

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Limits on what a step or a question may hold. A message on Marktplaats is
// short; these only keep a runaway model or a bad caller out of the database.
const (
	MaxCents  = 10_000_000 // €100,000, as the Koopregels' amounts (#76)
	MaxText   = 2000       // characters in a message or an answer
	MaxNote   = 500        // characters in a reason or a question's note
	MaxSends  = 5          // messages and bids in one step
	MaxWaitOn = 7 * 24 * time.Hour
)

// SendKind is what one buyer action does on Marktplaats (#75).
type SendKind string

const (
	SendMessage     SendKind = "message"
	SendBid         SendKind = "bid"
	SendWithdrawBid SendKind = "withdraw_bid"
)

// Send is one message or bid to send.
type Send struct {
	Kind        SendKind `json:"kind"`
	Text        string   `json:"text,omitempty"`
	AmountCents int64    `json:"amount_cents,omitempty"`
}

// Step is what one step of a negotiation does: what to send, in order, and
// where the negotiation then stands. An agent applies one inside its limits;
// outside them it asks the user, and a yes applies exactly the step the
// question holds. It travels as JSON in an approval, so a newer build can add
// fields; an older one ignores them.
type Step struct {
	Send []Send `json:"send,omitempty"`
	// To is the state after the step, "" to stay. Contacted comes from the
	// first message being sent, and WaitingForYou from a question, so neither
	// can be a step's To.
	To State `json:"to,omitempty"`
	// AgreedCents is the price, with To Agreed and only then.
	AgreedCents int64 `json:"agreed_cents,omitempty"`
	// Reason is the agent's short reason, kept with the negotiation.
	Reason string `json:"reason,omitempty"`
	// SeenSeq is the last event the agent read. A step is refused when the
	// seller or the user wrote after it.
	SeenSeq int64 `json:"seen_seq"`
	// Pickup is an agreed pickup (#81): with To PickupPlanned from Agreed, or
	// with To "" in PickupPlanned to move it.
	Pickup *Pickup `json:"pickup,omitempty"`
}

// ErrInvalidStep is wrapped by every error of Step.Validate and
// Question.Validate.
var ErrInvalidStep = errors.New("invalid step")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidStep, fmt.Sprintf(format, args...))
}

// TextOK reports whether s can be stored and sent: valid UTF-8 without NUL
// (Postgres refuses it), at most max characters.
func TextOK(s string, max int) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0) && utf8.RuneCountInString(s) <= max
}

// Validate checks the step on its own; the store checks it against the
// negotiation (CanMove from its state).
func (s Step) Validate() error {
	if len(s.Send) > MaxSends {
		return invalid("at most %d messages and bids in a step", MaxSends)
	}
	for i, send := range s.Send {
		switch send.Kind {
		case SendMessage:
			if strings.TrimSpace(send.Text) == "" || !TextOK(send.Text, MaxText) || send.AmountCents != 0 {
				return invalid("send %d: a message has a text of at most %d characters and no amount", i, MaxText)
			}
		case SendBid:
			if send.AmountCents <= 0 || send.AmountCents > MaxCents || send.Text != "" {
				return invalid("send %d: a bid has an amount from 1 cent to €100,000 and no text", i)
			}
		case SendWithdrawBid:
			if send.AmountCents != 0 || send.Text != "" {
				return invalid("send %d: taking a bid back has no amount or text", i)
			}
		default:
			return invalid("send %d: unknown kind %q", i, send.Kind)
		}
	}
	switch {
	case s.To == "":
	case !s.To.Valid():
		return invalid("unknown state %q", s.To)
	case s.To == Contacted || s.To == WaitingForYou || s.To == Cancelled:
		return invalid("a step can't move to %s", s.To)
	case s.To.Final() && len(s.Send) > 0:
		return invalid("a step that ends the negotiation sends nothing")
	}
	if (s.To == Agreed) != (s.AgreedCents > 0) || s.AgreedCents < 0 || s.AgreedCents > MaxCents {
		return invalid("an agreed price comes with moving to agreed, from 1 cent to €100,000")
	}
	if (s.To == PickupPlanned) && s.Pickup == nil || s.Pickup != nil && s.To != "" && s.To != PickupPlanned {
		return invalid("a planned pickup comes with moving to pickup_planned, or with staying there")
	}
	if s.Pickup != nil {
		if err := s.Pickup.Validate(); err != nil {
			return err
		}
	}
	if !TextOK(s.Reason, MaxNote) {
		return invalid("the reason is at most %d characters", MaxNote)
	}
	if s.SeenSeq < 0 {
		return invalid("seen_seq is never negative")
	}
	return nil
}

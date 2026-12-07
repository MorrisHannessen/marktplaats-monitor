package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
)

// The pickup the AI buyer agrees with the seller (#81): stored on the
// negotiation, a reminder before it and "Gelukt?" after it, each a negotiation
// event the Telegram sender (#79) turns into a message with buttons.

const (
	eventPickup         = "pickup"
	eventPickupCleared  = "pickup_cleared"
	eventPickupReminder = "pickup_reminder"
	eventPickupCheck    = "pickup_check"
	eventPickupFailed   = "pickup_failed"
)

// PickupView is a negotiation's planned pickup, for the dashboard.
type PickupView struct {
	AtMS       int64  `json:"at_ms"`
	Place      string `json:"place"`
	SellerName string `json:"seller_name,omitempty"`
	// Failed: the user said Niet gelukt to it, so it is answered (#144).
	Failed bool `json:"failed,omitempty"`
}

func pickupView(n db.Negotiation) *PickupView {
	if n.PickupAt == nil {
		return nil
	}
	return &PickupView{AtMS: n.PickupAt.UnixMilli(), Place: n.PickupPlace, SellerName: n.PickupSellerName}
}

// setPickup stores a step's pickup: from agreed with the move to
// pickup_planned, or in pickup_planned to move it. A yes of the user
// (actor user) to a pickup held for its distance keeps holding for moves; a
// yes to one held for its time only doesn't. A time less than PickupMinAhead
// away is refused: a yes that came too late. The same pickup confirmed again
// is no new event, so the buttons under its reminder still hold.
func setPickup(ctx context.Context, q *db.Queries, n *db.Negotiation, stepID string, step buyer.Step, actor string, now time.Time) error {
	from := buyer.State(n.State)
	if !(from == buyer.Agreed && step.To == buyer.PickupPlanned) && !(from == buyer.PickupPlanned && step.To == "") {
		return ErrNegotiationNotAllowed
	}
	p := step.Pickup
	at := p.At.UTC()
	if at.Before(now.Add(buyer.PickupMinAhead)) {
		return ErrNegotiationNotAllowed
	}
	if err := q.SetPickup(ctx, db.SetPickupParams{ID: n.ID, PickupAt: &at, Place: p.Place, SellerName: p.SellerName,
		DistanceOk: actor == byUser && p.DistanceAsked, StepID: stepID, Now: now}); err != nil {
		return err
	}
	if n.PickupAt != nil && n.PickupAt.Equal(at) && n.PickupPlace == p.Place {
		return nil
	}
	// The event says when; the place stays on the negotiation only, so its
	// retention is one column.
	data, err := json.Marshal(map[string]int64{"at_ms": at.UnixMilli()})
	if err != nil {
		return err
	}
	return addEvent(ctx, q, n.ID, event{kind: eventPickup, actor: actor, data: data}, now)
}

// unconfirmedPickup drops n's pickup when the step that planned it failed to
// send its message: the seller never got the confirmation.
func unconfirmedPickup(ctx context.Context, q *db.Queries, n *db.Negotiation, stepID string, now time.Time) error {
	if n.PickupAt == nil || n.PickupStepID == "" || n.PickupStepID != stepID {
		return nil
	}
	if err := q.ClearPickup(ctx, db.ClearPickupParams{ID: n.ID, Now: now}); err != nil {
		return err
	}
	return addEvent(ctx, q, n.ID, event{kind: eventPickupCleared, actor: byApp, reason: "bevestiging niet verstuurd"}, now)
}

// ErrNoPickup is returned when a negotiation has no planned pickup.
var ErrNoPickup = i18n.E("buyer.no_pickup")

// PickupVia is where the user's answer about a pickup comes from: the zero
// value for the dashboard. From Telegram, Seq is the event of the message the
// user answers (a reminder or "Gelukt?"), and Chat and Update the chat and
// the update, checked and confirmed in the same transaction.
type PickupVia struct {
	Seq, Chat, Update int64
	// AtMS is the pickup time the dashboard showed, Unix milliseconds;
	// Place, its place: a pickup moved to another place is another one.
	AtMS  int64
	Place string
	// Timed: the dashboard's buttons, which go by the time (#144): Lukt niet
	// before it, Gelukt and Niet gelukt from it on.
	Timed bool
}

// ErrPickupTime is a dashboard answer that doesn't fit the pickup's time:
// Lukt niet after it, Gelukt or Niet gelukt before it.
var ErrPickupTime = i18n.E("buyer.pickup_time")

// ErrPickupAt is a dashboard answer without the pickup it is about.
var ErrPickupAt = i18n.E("buyer.pickup_at")

// pickupPlanned reports whether n has a planned pickup, also while a question
// about it is open.
func pickupPlanned(n db.Negotiation) bool {
	state := buyer.State(n.State)
	if state == buyer.WaitingForYou && n.ResumeState != nil {
		state = buyer.State(*n.ResumeState)
	}
	return state == buyer.PickupPlanned && n.PickupAt != nil
}

// controlPickup runs change on the account's negotiation with a planned
// pickup. A pickup planned or moved after via.Seq is another one, and the
// answer doesn't count for it.
func (s *Store) controlPickup(ctx context.Context, account, id string, via PickupVia, now time.Time, change func(q *db.Queries, n *db.Negotiation) error) error {
	if !uuidPattern.MatchString(id) || !uuidPattern.MatchString(account) {
		return ErrNegotiationNotFound
	}
	return s.InTx(ctx, func(q *db.Queries) error {
		// The account's row, then the chat's, then the negotiation's: the
		// order of an account delete and of the other presses.
		if via.Chat != 0 {
			if _, err := q.BuyerAccountAllowed(ctx, account); errors.Is(err, pgx.ErrNoRows) {
				return ErrNegotiationNotFound
			} else if err != nil {
				return err
			}
			if err := lockBuyerChat(ctx, q, via.Chat, account); err != nil {
				return err
			}
		}
		n, err := q.LockNegotiationOf(ctx, db.LockNegotiationOfParams{ID: id, UserID: account})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNegotiationNotFound
		}
		if err != nil {
			return err
		}
		if buyer.State(n.State).Final() {
			return ErrNegotiationNotAllowed
		}
		if !pickupPlanned(n) {
			return ErrNoPickup
		}
		if via.AtMS != 0 && n.PickupAt.UnixMilli() != via.AtMS || via.Place != "" && n.PickupPlace != via.Place {
			return ErrNoPickup
		}
		// Niet gelukt answered this pickup: the first answer counts (#144).
		failed, err := q.PickupFailedSince(ctx, n.ID)
		if err != nil {
			return err
		}
		if failed {
			return ErrNoPickup
		}
		if via.Seq > 0 {
			last, err := q.LastPickupSeq(ctx, n.ID)
			if err != nil {
				return err
			}
			if last > via.Seq {
				return ErrNoPickup
			}
		}
		if err := change(q, &n); err != nil {
			return err
		}
		return confirmUpdate(ctx, q, via.Update, now)
	})
}

// CantMakePickup is the user's "lukt niet": the pickup is dropped and the
// agent plans a new one with the seller. An open question stays: it may hold
// a new time.
func (s *Store) CantMakePickup(ctx context.Context, account, id string, via PickupVia, now time.Time) error {
	return s.controlPickup(ctx, account, id, via, now, func(q *db.Queries, n *db.Negotiation) error {
		if via.Timed && !now.Before(*n.PickupAt) {
			return ErrPickupTime
		}
		if err := q.ClearPickup(ctx, db.ClearPickupParams{ID: n.ID, Now: now}); err != nil {
			return err
		}
		if err := addEvent(ctx, q, n.ID, event{kind: eventPickupCleared, actor: byUser}, now); err != nil {
			return err
		}
		return wake(ctx, q, n.ID, now, now)
	})
}

// PickupDone is the user's "Gelukt": the negotiation is done, and an open
// question closes.
func (s *Store) PickupDone(ctx context.Context, account, id string, via PickupVia, now time.Time) error {
	return s.controlPickup(ctx, account, id, via, now, func(q *db.Queries, n *db.Negotiation) error {
		if via.Timed && now.Before(*n.PickupAt) {
			return ErrPickupTime
		}
		if err := q.StopPickupChecks(ctx, db.StopPickupChecksParams{ID: n.ID, Checks: buyer.PickupChecks, Now: &now}); err != nil {
			return err
		}
		if err := closeQuestion(ctx, q, n, "cancelled", byUser, true, now); err != nil {
			return err
		}
		return move(ctx, q, n, buyer.Done, 0, byUser, "opgehaald", now)
	})
}

// PickupFailed is the user's "Niet gelukt": nothing is asked again, and the
// negotiation pauses until the user says what went wrong and what next.
func (s *Store) PickupFailed(ctx context.Context, account, id string, via PickupVia, now time.Time) error {
	return s.controlPickup(ctx, account, id, via, now, func(q *db.Queries, n *db.Negotiation) error {
		if via.Timed && now.Before(*n.PickupAt) {
			return ErrPickupTime
		}
		if err := q.StopPickupChecks(ctx, db.StopPickupChecksParams{ID: n.ID, Checks: buyer.PickupChecks, Now: &now}); err != nil {
			return err
		}
		if err := addEvent(ctx, q, n.ID, event{kind: eventPickupFailed, actor: byUser}, now); err != nil {
			return err
		}
		_, err := pause(ctx, q, n, now)
		return err
	})
}

// PickupMessages writes the reminders and "Gelukt?" events that are due, and
// returns how many. It runs without the agent and its claim: a pause, a take
// over or the AI's budget don't hold them up, and a pickup's time is set.
func (s *Store) PickupMessages(ctx context.Context, now time.Time) (int, error) {
	ids, err := s.Queries.PickupsDue(ctx, db.PickupsDueParams{RemindUntil: now.Add(buyer.PickupReminderBefore), Now: now,
		CheckBefore: now.Add(-buyer.PickupCheckAfter), Checks: buyer.PickupChecks, AgainBefore: now.Add(-buyer.PickupCheckAgain)})
	if err != nil {
		return 0, err
	}
	written := 0
	for _, id := range ids {
		err := s.InTx(ctx, func(q *db.Queries) error {
			n, err := q.LockNegotiation(ctx, id)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil || !pickupPlanned(n) || n.DryRun {
				return err
			}
			at := *n.PickupAt
			switch {
			case n.PickupRemindedAt == nil && !at.After(now.Add(buyer.PickupReminderBefore)) && at.After(now):
				if err := q.MarkPickupReminded(ctx, db.MarkPickupRemindedParams{ID: id, Now: &now}); err != nil {
					return err
				}
				written++
				return addEvent(ctx, q, id, event{kind: eventPickupReminder, actor: byApp}, now)
			case n.PickupChecks == 0 && !at.After(now.Add(-buyer.PickupCheckAfter)),
				n.PickupChecks > 0 && n.PickupChecks < buyer.PickupChecks && n.PickupCheckedAt != nil && !n.PickupCheckedAt.After(now.Add(-buyer.PickupCheckAgain)):
				if err := q.MarkPickupChecked(ctx, db.MarkPickupCheckedParams{ID: id, Now: &now}); err != nil {
					return err
				}
				written++
				return addEvent(ctx, q, id, event{kind: eventPickupCheck, actor: byApp}, now)
			}
			return nil
		})
		if err != nil {
			return written, err
		}
	}
	return written, nil
}

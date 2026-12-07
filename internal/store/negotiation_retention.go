package store

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/db"
)

// How long a negotiation is kept, and when one nothing happens in ends. What
// a seller and the buyer wrote is personal data (it can hold an address or a
// phone number, the user's own too); docs/LEGITIMATE-INTEREST.md weighs it.
// Everything is kept while a negotiation is open. prune-listings applies
// these every night; docs/BUYER.md lists them.
const (
	// NegotiationTextRetention is how long after a negotiation finished its
	// texts are kept: messages, reasons, questions and answers, and the texts
	// of its actions. Then they are blanked.
	NegotiationTextRetention = 90 * 24 * time.Hour
	// NegotiationRetention is how long after it finished a negotiation is
	// kept at all, like a saved deal (SavedDealRetention).
	NegotiationRetention = 365 * 24 * time.Hour
	// NegotiationIdle is how long an open negotiation can go without any
	// event. Then one before money moves (IdleStopStates) is stopped (reason
	// "idle"): the agent gives up long before this, so one still open has
	// gone wrong. One after (IdleNoticeStates) gets one "idle" event and
	// stays open.
	NegotiationIdle = 30 * 24 * time.Hour
	// NegotiationIdleLong is how long one of IdleNoticeStates stays open
	// without an event before it is stopped too (reason "idle_long"), so
	// nothing stays open, and kept, for ever.
	NegotiationIdleLong = 180 * 24 * time.Hour
	// DryRunIdle is how long a dry run (#79) stays open without an event.
	// Nothing reaches the seller, so after its first decisions nothing more
	// comes; stopped (reason "dry_run_idle"), it no longer holds the listing.
	DryRunIdle = 24 * time.Hour
)

// IdleStopStates are the states a negotiation is stopped in after
// NegotiationIdle: before money moves. A question counts as the state it was
// asked in.
var IdleStopStates = []buyer.State{buyer.Found, buyer.Contacted, buyer.Negotiating, buyer.Agreed}

// IdleNoticeStates are the states that only get an "idle" event after
// NegotiationIdle, and are stopped after NegotiationIdleLong: money moved or
// is about to.
var IdleNoticeStates = []buyer.State{buyer.PickupPlanned, buyer.Ordered, buyer.Paid}

// negotiationBatch is how many negotiations one transaction of the pruning
// handles, and negotiationBatches how many batches one run does at most: what
// is left waits for the next night.
const (
	negotiationBatch   = 200
	negotiationBatches = 100
)

// PrunedNegotiations is what PruneNegotiations did.
type PrunedNegotiations struct {
	Stopped int64 // open ones idle for too long
	Noticed int64 // open ones that got an idle event
	Cleared int64 // finished ones whose texts were blanked
	Deleted int64 // finished ones deleted, with their events
	Places  int64 // pickups whose seller address and name were blanked (#81)
}

// idleState is the state that counts for the idle rules: a question counts
// as the state it was asked in.
func idleState(n db.Negotiation) buyer.State {
	if buyer.State(n.State) == buyer.WaitingForYou && n.ResumeState != nil {
		return buyer.State(*n.ResumeState)
	}
	return buyer.State(n.State)
}

// PruneNegotiations stops or notes the idle negotiations, blanks the texts of
// those that finished NegotiationTextRetention ago and deletes those that
// finished NegotiationRetention ago. It is safe to repeat and to stop halfway.
func (s *Store) PruneNegotiations(ctx context.Context, now time.Time) (PrunedNegotiations, error) {
	var out PrunedNegotiations
	if err := s.pruneIdle(ctx, now, &out); err != nil {
		return out, err
	}
	for range negotiationBatches {
		var cleared int64
		err := s.InTx(ctx, func(q *db.Queries) error {
			// The negotiations first, locked, as everything else takes them
			// before their events, questions and actions.
			ids, err := q.LockNegotiationsToClear(ctx, db.LockNegotiationsToClearParams{Before: now.Add(-NegotiationTextRetention), RowLimit: negotiationBatch})
			if err != nil || len(ids) == 0 {
				return err
			}
			for _, clear := range []func(context.Context, []string) error{q.ClearEventTexts, q.ClearApprovalTexts, q.ClearActionTexts} {
				if err := clear(ctx, ids); err != nil {
					return err
				}
			}
			// Up to the last event, which nobody can add to while the row is
			// held: a later one is blanked the next time.
			cleared, err = q.MarkTextsCleared(ctx, db.MarkTextsClearedParams{Ids: ids, Now: now})
			return err
		})
		if err != nil {
			return out, err
		}
		out.Cleared += cleared
		if cleared < negotiationBatch {
			break
		}
	}
	before := now.Add(-buyer.PickupPlaceRetention)
	places, err := s.Queries.BlankOldPickupPlaces(ctx, db.BlankOldPickupPlacesParams{Before: before, Now: now})
	if err != nil {
		return out, err
	}
	steps, err := s.Queries.BlankOldPickupStepPlaces(ctx, before)
	if err != nil {
		return out, err
	}
	// The Telegram messages that showed them turn neutral; the status
	// message is drawn again (BuyerStatusToUpdate).
	if _, err := s.Queries.RetireBlankedPickupMessages(ctx, db.RetireBlankedPickupMessagesParams{Before: before, Now: now}); err != nil {
		return out, err
	}
	out.Places = places + steps
	deleted, err := s.Queries.DeleteFinishedNegotiations(ctx, now.Add(-NegotiationRetention))
	out.Deleted = deleted
	return out, err
}

// pruneIdle stops the idle negotiations of IdleStopStates and those of
// IdleNoticeStates idle for NegotiationIdleLong, and writes the one "idle"
// event of the rest.
func (s *Store) pruneIdle(ctx context.Context, now time.Time, out *PrunedNegotiations) error {
	if err := s.pruneDryRuns(ctx, now, out); err != nil {
		return err
	}
	idleSince, longSince := now.Add(-NegotiationIdle), now.Add(-NegotiationIdleLong)
	notice := make([]string, len(IdleNoticeStates))
	for i, state := range IdleNoticeStates {
		notice[i] = string(state)
	}
	for range negotiationBatches {
		ids, err := s.Queries.IdleNegotiations(ctx, db.IdleNegotiationsParams{Before: idleSince, NoticeStates: notice, LongBefore: longSince, RowLimit: negotiationBatch})
		if err != nil {
			return err
		}
		for _, id := range ids {
			var stopped, noticed bool
			err := s.InTx(ctx, func(q *db.Queries) error {
				n, err := q.LockNegotiation(ctx, id)
				if errors.Is(err, pgx.ErrNoRows) {
					return errSkip
				}
				if err != nil {
					return err
				}
				// Something may have happened since the list was read.
				if buyer.State(n.State).Final() || !n.LastEventAt.Before(idleSince) {
					return errSkip
				}
				state := idleState(n)
				switch {
				case slices.Contains(IdleStopStates, state):
					stopped = true
					return move(ctx, q, &n, buyer.Stopped, 0, byApp, ReasonIdle, now)
				case n.LastEventAt.Before(longSince):
					stopped = true
					return move(ctx, q, &n, buyer.Stopped, 0, byApp, ReasonIdleLong, now)
				case n.IdleNoticedAt == nil || n.IdleNoticedAt.Before(n.LastEventAt):
					noticed = true
					return addQuietEvent(ctx, q, n.ID, event{kind: eventIdle, actor: byApp, reason: ReasonIdle}, now)
				}
				return errSkip
			})
			if errors.Is(err, errSkip) {
				continue
			}
			if err != nil {
				return err
			}
			if stopped {
				out.Stopped++
			}
			if noticed {
				out.Noticed++
			}
		}
		if len(ids) < negotiationBatch {
			return nil
		}
	}
	return nil
}

// pruneDryRuns stops the dry runs idle for DryRunIdle.
func (s *Store) pruneDryRuns(ctx context.Context, now time.Time, out *PrunedNegotiations) error {
	since := now.Add(-DryRunIdle)
	for range negotiationBatches {
		ids, err := s.Queries.IdleDryRuns(ctx, db.IdleDryRunsParams{Before: since, Now: now, RowLimit: negotiationBatch})
		if err != nil {
			return err
		}
		for _, id := range ids {
			err := s.InTx(ctx, func(q *db.Queries) error {
				n, err := q.LockNegotiation(ctx, id)
				if errors.Is(err, pgx.ErrNoRows) {
					return errSkip
				}
				if err != nil {
					return err
				}
				if buyer.State(n.State).Final() || !n.DryRun || !n.LastEventAt.Before(since) ||
					n.PausedAt != nil || n.WakeAt != nil && n.WakeAt.After(now) {
					return errSkip
				}
				// A question that still asks waits on the user, not the seller.
				open, err := q.OpenApproval(ctx, id)
				if err == nil && open.ExpiresAt.After(now) {
					return errSkip
				}
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
				return move(ctx, q, &n, buyer.Stopped, 0, byApp, ReasonDryRunIdle, now)
			})
			if errors.Is(err, errSkip) {
				continue
			}
			if err != nil {
				return err
			}
			out.Stopped++
		}
		if len(ids) < negotiationBatch {
			return nil
		}
	}
	return nil
}

// errSkip rolls back a transaction that found nothing to do.
var errSkip = errors.New("nothing to do")

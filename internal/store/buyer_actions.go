package store

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/db"
)

// What the buyer still has to send to Marktplaats: buyer_actions. A step
// queues them under a key, so they are queued once; the sender (#75) claims
// one at a time per account, sends it and finishes it. The claim checks
// #83's switches and the caps on messages and bids, also for a yes given
// hours ago; ActionSendable checks the stops and the spend caps again right
// before anything goes out.

var (
	// ErrNoAction: nothing to send now.
	ErrNoAction = errors.New("nothing to send now")
	// ErrActionClaimLost: the action's claim ran out and another sender took
	// it, or it was finished already.
	ErrActionClaimLost = errors.New("the claim on this action is gone")
)

// Action is a message or bid the buyer queued, sent, or kept as a dry run.
type Action struct {
	ID          string         `json:"id"`
	Kind        buyer.SendKind `json:"kind"`
	Text        string         `json:"text,omitempty"`
	AmountCents *int64         `json:"amount_cents,omitempty"`
	MadeBy      string         `json:"made_by"`
	Status      string         `json:"status"`
	CreatedMS   int64          `json:"created_ms"`
	FinishedMS  *int64         `json:"finished_ms"`
	Error       string         `json:"error,omitempty"`
	// ApprovalID is the question whose answer queued it: a yes (its step) or
	// the user's own words (write). "" for what the AI queued on its own.
	ApprovalID string `json:"approval_id,omitempty"`
	// ExternalID is Marktplaats' ID for it once sent, when it gave one.
	ExternalID string `json:"external_id,omitempty"`
	// QueuedAt is when it was queued, to the microsecond, as the events' At.
	QueuedAt time.Time `json:"-"`
	// StepID is the step that queued it: every action of one step has it.
	StepID string `json:"-"`
}

// approvalKey starts the send key of every action an answer queued: a yes's
// step (approval:<id>:0, :1, …) and the user's own words (approval:<id>:write).
// Their step ID is the approval's ID.
const approvalKey = "approval:"

func actionView(a db.BuyerAction) Action {
	out := Action{ID: a.ID, Kind: buyer.SendKind(a.Kind), Text: a.Body, AmountCents: a.AmountCents, MadeBy: a.MadeBy, Status: a.Status,
		CreatedMS: a.CreatedAt.UnixMilli(), FinishedMS: msOf(a.FinishedAt), Error: a.Error, ExternalID: valueOf(a.ExternalID), QueuedAt: a.CreatedAt, StepID: a.StepID}
	if strings.HasPrefix(a.SendKey, approvalKey+a.StepID+":") {
		out.ApprovalID = a.StepID
	}
	return out
}

// queueAction queues one message or bid of n under key, or keeps it as a
// dry run. A dry run moves a found negotiation to contacted as if its first
// message went out, so it can go on deciding.
func queueAction(ctx context.Context, q *db.Queries, n *db.Negotiation, key, stepID string, position int, kind buyer.SendKind, text string, amount *int64, madeBy string, now time.Time) error {
	status := "pending"
	if n.DryRun {
		status = "dry_run"
	}
	seq, err := q.NextActionSeq(ctx, n.ID)
	if err != nil {
		return err
	}
	if _, err := q.InsertBuyerAction(ctx, db.InsertBuyerActionParams{NegotiationID: n.ID, UserID: n.UserID, SendKey: key, StepID: stepID,
		Position: int32(position), Seq: seq, Kind: string(kind), Body: text, AmountCents: amount, MadeBy: madeBy, Status: status, Now: now}); err != nil {
		return err
	}
	if n.DryRun && kind != buyer.SendWithdrawBid && buyer.State(n.State) == buyer.Found {
		return move(ctx, q, n, buyer.Contacted, 0, byApp, ReasonFirstMessage, now)
	}
	return nil
}

// ClaimedAction is an action a sender claimed. ClaimID is the claim's token.
// Unsure is true when an earlier claim ran out while sending it: whether it
// went out is unknown, so read the chat or the bids before sending again.
type ClaimedAction struct {
	ID            string
	ClaimID       string
	LockedUntil   time.Time
	NegotiationID string
	Account       string
	ItemID        string
	Kind          buyer.SendKind
	Text          string
	AmountCents   int64
	MadeBy        string
	Attempts      int
	Unsure        bool
	// ConversationID is the negotiation's chat on Marktplaats, "" until found (#75).
	ConversationID string
	// Releases is how often it was handed back after an error (#75).
	Releases int
	// CreatedAt is when it was queued: nothing of it went out before.
	CreatedAt time.Time
}

// ClaimAction claims the next action to send for lease, or returns
// ErrNoAction: the first unsent action of its negotiation, while that is
// open and not paused (the AI's only while the AI drives), of an admin's
// account that isn't blocked or deleted and sends nothing else.
func (s *Store) ClaimAction(ctx context.Context, worker string, now time.Time, lease time.Duration) (ClaimedAction, error) {
	return s.ClaimActionPaced(ctx, worker, now, lease, Pace{})
}

// Pace is how fast one account may act (#75, until #83's caps): Gap after
// its last finished action, and at most Day actions a day. Zero is no limit.
type Pace struct {
	Gap time.Duration
	Day int
}

// ClaimActionPaced is ClaimAction for accounts within pace only.
func (s *Store) ClaimActionPaced(ctx context.Context, worker string, now time.Time, lease time.Duration, pace Pace) (ClaimedAction, error) {
	var out ClaimedAction
	if !workerOK(worker, lease) {
		return out, ErrWorker
	}
	if err := s.endStaleActions(ctx, now); err != nil {
		return out, err
	}
	if err := s.expireHeldActions(ctx, now); err != nil {
		return out, err
	}
	// Another sender claiming an action of the same account at the same
	// moment makes this one lose the race (the unique index on what is
	// sending): try the next account, a few times.
	skip := []string{}
	for range 3 {
		var lost string
		out, lost, err := s.claimAction(ctx, worker, now, lease, pace, skip)
		if lost == "" {
			return out, err
		}
		skip = append(skip, lost)
	}
	return out, ErrNoAction
}

// claimAction is one try of ClaimAction, without the accounts in skip. When
// it loses the race for an account, it returns that account.
func (s *Store) claimAction(ctx context.Context, worker string, now time.Time, lease time.Duration, pace Pace, skip []string) (ClaimedAction, string, error) {
	day := int64(pace.Day)
	if day <= 0 {
		day = math.MaxInt64
	}
	var out ClaimedAction
	var user string
	err := s.InTx(ctx, func(q *db.Queries) error {
		l := s.limits()
		picked, err := q.PickBuyerAction(ctx, db.PickBuyerActionParams{Now: now, SkipUsers: skip, GapSince: now.Add(-pace.Gap), DaySince: now.Add(-24 * time.Hour), DayCap: day,
			MessageCap: int64(l.Messages), BidCap: int64(l.Bids)})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoAction
		}
		if err != nil {
			return err
		}
		user = picked.UserID
		a, err := q.ClaimBuyerAction(ctx, db.ClaimBuyerActionParams{ID: picked.ID, Worker: worker, LockedUntil: now.Add(lease)})
		if err != nil {
			return err
		}
		chat, err := q.NegotiationChat(ctx, a.NegotiationID)
		if err != nil {
			return err
		}
		out = ClaimedAction{ID: a.ID, ClaimID: valueOf(a.ClaimID), LockedUntil: valueOf(a.LockedUntil), NegotiationID: a.NegotiationID,
			Account: a.UserID, ItemID: chat.ItemID, ConversationID: valueOf(chat.ConversationID), Kind: buyer.SendKind(a.Kind), Text: a.Body, AmountCents: valueOf(a.AmountCents),
			MadeBy: a.MadeBy, Attempts: int(a.Attempts), Unsure: picked.Status == "sending", Releases: int(a.Releases), CreatedAt: a.CreatedAt}
		return nil
	})
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
		return ClaimedAction{}, user, nil
	}
	return out, "", err
}

// endStaleActions ends the actions whose sender's lease ran out while
// sending, on a negotiation that can't send them again (ended, paused, a dry
// run, or taken over for an AI action): as failed, "unsure" whether they went
// out, with an event the user sees. Left sending, one would hold its account
// for ever, as an account sends one action at a time.
func (s *Store) endStaleActions(ctx context.Context, now time.Time) error {
	stale, err := s.Queries.StaleBuyerActions(ctx, now)
	if err != nil {
		return err
	}
	for _, found := range stale {
		err := s.InTx(ctx, func(q *db.Queries) error {
			n, err := q.LockNegotiation(ctx, found.NegotiationID)
			if err != nil {
				return err
			}
			a, err := q.LockStaleBuyerAction(ctx, db.LockStaleBuyerActionParams{ID: found.ID, Now: now})
			if errors.Is(err, pgx.ErrNoRows) {
				return errSkip
			}
			if err != nil {
				return err
			}
			// The negotiation may have been resumed or handed back since.
			if n.FinishedAt == nil && n.PausedAt == nil && !n.DryRun && (a.MadeBy == byUser || n.Driver == driverAI) {
				return errSkip
			}
			if err := q.FinishBuyerAction(ctx, db.FinishBuyerActionParams{ID: a.ID, Status: "failed", Error: ReasonUnsure, Now: now}); err != nil {
				return err
			}
			if _, err := q.CancelStepActions(ctx, db.CancelStepActionsParams{NegotiationID: n.ID, StepID: a.StepID, Now: now}); err != nil {
				return err
			}
			if err := addEvent(ctx, q, n.ID, event{kind: eventActionFailed, actor: byApp, reason: ReasonUnsure}, now); err != nil {
				return err
			}
			if err := closeQuestion(ctx, q, &n, "superseded", byApp, true, now); err != nil {
				return err
			}
			return wake(ctx, q, n.ID, now, now)
		})
		if err != nil && !errors.Is(err, errSkip) {
			return err
		}
	}
	return nil
}

// ActionResult is what sending an action came to.
type ActionResult struct {
	Sent bool
	// ExternalID is Marktplaats' ID of the message or bid, when it gave one.
	ExternalID string
	// Error says why it failed: no message text, a short reason.
	Error string
}

// FinishAction records what sending a claimed action came to. Sent adds the
// message or bid to the negotiation's events (and moves a found negotiation
// to contacted with its first message). Failed cancels the rest of its step
// and wakes the agent.
func (s *Store) FinishAction(ctx context.Context, id, claimID string, result ActionResult, now time.Time) error {
	if !uuidPattern.MatchString(id) || !uuidPattern.MatchString(claimID) {
		return ErrActionClaimLost
	}
	if !buyer.TextOK(result.ExternalID, 200) {
		result.ExternalID = ""
	}
	if !buyer.TextOK(result.Error, buyer.MaxNote) {
		result.Error = "failed"
	}
	return s.InTx(ctx, func(q *db.Queries) error {
		negotiation, err := q.BuyerActionNegotiation(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrActionClaimLost
		}
		if err != nil {
			return err
		}
		n, err := q.LockNegotiation(ctx, negotiation)
		if err != nil {
			return err
		}
		a, err := q.LockClaimedBuyerAction(ctx, db.LockClaimedBuyerActionParams{ID: id, ClaimID: claimID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrActionClaimLost
		}
		if err != nil {
			return err
		}
		if !result.Sent {
			// A question asked on a thread where this was going out no longer
			// holds: the agent asks again.
			if err := failAction(ctx, q, &n, a, result.Error, now); err != nil {
				return err
			}
			if result.Error == ReasonUnsure && n.Driver == driverAI && n.PausedAt == nil && n.FinishedAt == nil {
				// Whether it arrived is unknown (#83, fail closed): the AI
				// doesn't go on blind; the user looks on Marktplaats.
				return askUnsure(ctx, q, &n, a, now)
			}
			if result.Error == ReasonCap && a.MadeBy == byAI && n.Driver == driverAI && n.PausedAt == nil && n.FinishedAt == nil {
				// The spend caps no longer allow the AI's bid: the user
				// decides.
				return askOverCap(ctx, q, &n, a, now)
			}
			return nil
		}
		external := result.ExternalID
		if external != "" {
			// The inbox reader may have stored it first.
			seen, err := q.EventWithExternalID(ctx, db.EventWithExternalIDParams{NegotiationID: n.ID, ExternalID: &external})
			if err != nil {
				return err
			}
			if seen {
				external = ""
			}
		}
		if err := q.FinishBuyerAction(ctx, db.FinishBuyerActionParams{ID: id, Status: "sent", ExternalID: optional(result.ExternalID), Now: now}); err != nil {
			return err
		}
		kind := map[string]string{"message": eventMessageOut, "bid": eventBidOut, "withdraw_bid": eventBidWithdrawn}[a.Kind]
		rule, err := json.Marshal(map[string]string{"rule": actionRule(a)})
		if err != nil {
			return err
		}
		if err := addEvent(ctx, q, n.ID, event{kind: kind, actor: a.MadeBy, body: a.Body, amount: a.AmountCents, externalID: external, data: rule}, now); err != nil {
			return err
		}
		// A message or an opening bid is the first contact.
		if a.Kind == string(buyer.SendWithdrawBid) {
			return nil
		}
		switch {
		case buyer.State(n.State) == buyer.Found:
			return move(ctx, q, &n, buyer.Contacted, 0, byApp, ReasonFirstMessage, now)
		case buyer.State(n.State) == buyer.WaitingForYou && valueOf(n.ResumeState) == string(buyer.Found):
			// Asked before the first message went out: the question goes
			// back to contacted.
			contacted := string(buyer.Contacted)
			n.ResumeState = &contacted
			return setState(ctx, q, &n, now)
		}
		return nil
	})
}

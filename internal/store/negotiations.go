package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
)

// The AI buyer's negotiations (#77): one per account and listing while it is
// open, with every message, bid, question and decision in order. The agent
// (#78) claims one, takes one step and lets it go; the sender (#75) sends what
// a step queued; Telegram (#79), the dashboard (#80) and MCP (#99) answer the
// questions. See docs/BUYER.md.

// Errors a user can see.
var (
	ErrNegotiationNotFound   = i18n.E("buyer.not_found")
	ErrNegotiationNotAllowed = i18n.E("buyer.not_allowed")
	ErrNegotiationProduct    = i18n.E("buyer.product")
	ErrNegotiationListing    = i18n.E("buyer.listing")
	ErrNegotiationCursor     = i18n.E("buyer.cursor")
	ErrNegotiationView       = i18n.E("buyer.view")
	ErrNegotiationSeller     = i18n.E("buyer.seller_skipped")
)

// Errors for the agent and the sender.
var (
	// ErrNoNegotiation: no negotiation is due now.
	ErrNoNegotiation = errors.New("no negotiation is due")
	// ErrClaimLost: the claim ran out and someone else may have it, or the
	// negotiation was paused, taken over or ended meanwhile.
	ErrClaimLost = errors.New("the claim on this negotiation is gone")
	// ErrStepDone: this claim applied its step already. A retry after a
	// commit that seemed to fail lands here, and nothing is queued twice.
	ErrStepDone = errors.New("this claim has applied its step")
	// ErrThreadChanged: the seller or the user added something after the
	// event the step was decided on. Read the thread again.
	ErrThreadChanged = errors.New("the seller or the user added something after the step was decided")
	// ErrQuestionOpen: a question to the user is open.
	ErrQuestionOpen = errors.New("a question to the user is open")
	// ErrWorker: a claim needs a worker name (at most 100 characters) and a
	// lease.
	ErrWorker = errors.New("a claim needs a worker name of at most 100 characters and a lease")
)

// workerOK reports whether a claim's worker and lease can be stored.
func workerOK(worker string, lease time.Duration) bool {
	return worker != "" && buyer.TextOK(worker, 100) && lease > 0
}

// afterLock is the time to check deadlines against once a lock is held: the
// database's clock now, or now when that is later. Waiting for the lock can
// take a while, and a question or a lease may run out meanwhile.
func afterLock(ctx context.Context, q *db.Queries, now time.Time) (time.Time, error) {
	clock, err := q.ClockAfterLock(ctx)
	if err != nil {
		return now, err
	}
	if clock.After(now) {
		return clock, nil
	}
	return now, nil
}

// NegotiationPage is how many negotiations one page of the list holds.
const NegotiationPage = 50

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Event kinds and who did what.
const (
	eventMessageIn      = "message_in"
	eventMessageOut     = "message_out"
	eventBidIn          = "bid_in"
	eventBidOut         = "bid_out"
	eventBidWithdrawn   = "bid_withdrawn"
	eventQuestion       = "question"
	eventQuestionClosed = "question_closed"
	eventAnswer         = "answer"
	eventState          = "state"
	eventReason         = "reason"
	eventPaused         = "paused"
	eventResumed        = "resumed"
	eventTakenOver      = "taken_over"
	eventHandedBack     = "handed_back"
	eventRules          = "rules"
	eventActionFailed   = "action_failed"
	eventIdle           = "idle"

	bySeller = "seller"
	byAI     = "ai"
	byUser   = "user"
	byApp    = "app"

	driverAI   = "ai"
	driverUser = "user"
)

// Reasons the app writes on its own events; the screens translate them.
const (
	ReasonIdle           = "idle"
	ReasonAccountDeleted = "account_deleted"
	ReasonSellerAnswered = "seller_answered"
	ReasonFirstMessage   = "first_message"
	// ReasonUnsure: a send whose result is unknown ended as failed.
	ReasonUnsure = "unsure"
	// ReasonIdleLong: stopped after NegotiationIdleLong without an event.
	ReasonIdleLong = "idle_long"
	// ReasonDryRunIdle: a dry run stopped after DryRunIdle without an event.
	ReasonDryRunIdle = "dry_run_idle"
)

// Negotiation is one negotiation as the list shows it.
type Negotiation struct {
	ID          string `json:"id"`
	ProductID   string `json:"product_id"`
	Product     string `json:"product"`
	ItemID      string `json:"item_id"`
	Title       string `json:"title"`
	URL         string `json:"url"`
	AskingCents *int64 `json:"asking_cents"`
	// UsualCents is the product's usual asking price when it started (#80).
	UsualCents *int64      `json:"usual_cents"`
	PriceType  string      `json:"price_type"`
	State      buyer.State `json:"state"`
	// ResumeState is where it goes back to after the open question.
	ResumeState buyer.State `json:"resume_state,omitempty"`
	Driver      string      `json:"driver"`
	Paused      bool        `json:"paused"`
	DryRun      bool        `json:"dry_run"`
	AgreedCents *int64      `json:"agreed_cents"`
	CreatedMS   int64       `json:"created_ms"`
	UpdatedMS   int64       `json:"updated_ms"`
	FinishedMS  *int64      `json:"finished_ms"`
	// AICostMicroUSD is what the AI buyer spent on it, in millionths of a
	// dollar, every paid call counted (#78).
	AICostMicroUSD int64 `json:"ai_cost_micro_usd"`
	// Pickup is the planned pickup (#81), nil without one.
	Pickup *PickupView `json:"pickup"`
	// PickupDistanceOK: the user said yes to a pickup further than max_km,
	// or of unknown distance; it holds for moving it (#81).
	PickupDistanceOK bool `json:"-"`
	// Question is the open question, nil without one.
	Question  *Approval `json:"question"`
	LastEvent *Event    `json:"last_event"`
}

// NegotiationList is one page of an account's negotiations, newest first.
// Next is the cursor of the next page, "" at the end.
type NegotiationList struct {
	Items []Negotiation `json:"items"`
	Next  string        `json:"next"`
}

// NegotiationDetail is one negotiation with everything that happened.
type NegotiationDetail struct {
	Negotiation
	Rules   json.RawMessage `json:"rules"`
	Events  []Event         `json:"events"`
	Actions []Action        `json:"actions"`
}

// Event is one thing that happened in a negotiation. Body is what a seller
// or the user wrote: untrusted text, to be shown as text.
type Event struct {
	Seq         int64           `json:"seq"`
	ID          string          `json:"id"`
	AtMS        int64           `json:"at_ms"`
	Kind        string          `json:"kind"`
	Actor       string          `json:"actor"`
	Body        string          `json:"body,omitempty"`
	AmountCents *int64          `json:"amount_cents,omitempty"`
	StateFrom   string          `json:"state_from,omitempty"`
	StateTo     string          `json:"state_to,omitempty"`
	ApprovalID  string          `json:"approval_id,omitempty"`
	Reason      string          `json:"reason,omitempty"`
	Data        json.RawMessage `json:"data,omitempty"`
	// At is when it happened, to the microsecond, as an action's QueuedAt.
	At time.Time `json:"-"`
}

func msOf(t *time.Time) *int64 {
	if t == nil {
		return nil
	}
	ms := t.UnixMilli()
	return &ms
}

func valueOf[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func eventView(e db.NegotiationEvent) Event {
	return Event{Seq: e.Seq, ID: e.ID, AtMS: e.At.UnixMilli(), Kind: e.Kind, Actor: e.Actor, Body: e.Body, AmountCents: e.AmountCents,
		StateFrom: valueOf(e.StateFrom), StateTo: valueOf(e.StateTo), ApprovalID: valueOf(e.ApprovalID), Reason: e.Reason, Data: json.RawMessage(e.Data), At: e.At}
}

func negotiationView(n db.Negotiation, product string) Negotiation {
	return Negotiation{ID: n.ID, ProductID: n.WatchID, Product: product, ItemID: n.ItemID, Title: n.Title, URL: n.URL,
		AskingCents: n.AskingCents, UsualCents: n.UsualCents, PriceType: n.PriceType, State: buyer.State(n.State), ResumeState: buyer.State(valueOf(n.ResumeState)),
		Driver: n.Driver, Paused: n.PausedAt != nil, DryRun: n.DryRun, AgreedCents: n.AgreedCents,
		CreatedMS: n.CreatedAt.UnixMilli(), UpdatedMS: n.UpdatedAt.UnixMilli(), FinishedMS: msOf(n.FinishedAt),
		AICostMicroUSD: n.AICostMicroUsd, Pickup: pickupView(n), PickupDistanceOK: n.PickupDistanceOk}
}

// event is a new event of a negotiation.
type event struct {
	kind, actor, body, reason string
	amount                    *int64
	from, to                  buyer.State
	approval, externalID      string
	data                      []byte
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// addEvent adds e to negotiation id, numbered after the last one. The caller
// holds the negotiation's row, so the numbers follow the order exactly.
func addEvent(ctx context.Context, q *db.Queries, id string, e event, now time.Time) error {
	seq, err := q.NextEventSeq(ctx, db.NextEventSeqParams{ID: id, At: now})
	if err != nil {
		return err
	}
	_, err = q.InsertEvent(ctx, db.InsertEventParams{
		NegotiationID: id, Seq: seq, At: now, Kind: e.kind, Actor: e.actor, Body: e.body, AmountCents: e.amount,
		StateFrom: optional(string(e.from)), StateTo: optional(string(e.to)), ApprovalID: optional(e.approval),
		Reason: e.reason, Data: e.data, ExternalID: optional(e.externalID),
	})
	return err
}

// addQuietEvent adds e like addEvent, without counting as something
// happening: last_event_at stays, so the idle periods keep running. For the
// idle notice.
func addQuietEvent(ctx context.Context, q *db.Queries, id string, e event, now time.Time) error {
	seq, err := q.NextQuietEventSeq(ctx, db.NextQuietEventSeqParams{ID: id, At: &now})
	if err != nil {
		return err
	}
	_, err = q.InsertEvent(ctx, db.InsertEventParams{NegotiationID: id, Seq: seq, At: now, Kind: e.kind, Actor: e.actor, Reason: e.reason})
	return err
}

// setState writes n's state as it is in memory.
func setState(ctx context.Context, q *db.Queries, n *db.Negotiation, now time.Time) error {
	return q.SetNegotiationState(ctx, db.SetNegotiationStateParams{ID: n.ID, State: n.State, ResumeState: n.ResumeState,
		AgreedCents: n.AgreedCents, FinishedAt: n.FinishedAt, Now: now})
}

// move moves n to state to, if the diagram allows it, with an event. A final
// state closes the open question and cancels everything not sent yet.
func move(ctx context.Context, q *db.Queries, n *db.Negotiation, to buyer.State, agreedCents int64, actor, reason string, now time.Time) error {
	if !buyer.CanMove(buyer.State(n.State), to) {
		return ErrNegotiationNotAllowed
	}
	return moveTo(ctx, q, n, to, agreedCents, actor, reason, now)
}

// moveTo is move without the diagram's check: the caller made sure to can
// be reached from where n is.
func moveTo(ctx context.Context, q *db.Queries, n *db.Negotiation, to buyer.State, agreedCents int64, actor, reason string, now time.Time) error {
	from := buyer.State(n.State)
	if to.Final() {
		if err := closeQuestion(ctx, q, n, "cancelled", actor, false, now); err != nil {
			return err
		}
		if _, err := q.CancelPendingActions(ctx, db.CancelPendingActionsParams{NegotiationID: n.ID, Now: now}); err != nil {
			return err
		}
		n.FinishedAt = &now
	}
	if agreedCents > 0 {
		n.AgreedCents = &agreedCents
	}
	n.State, n.ResumeState = string(to), nil
	if err := setState(ctx, q, n, now); err != nil {
		return err
	}
	e := event{kind: eventState, actor: actor, from: from, to: to, reason: reason}
	if agreedCents > 0 {
		e.amount = &agreedCents
	}
	return addEvent(ctx, q, n.ID, e, now)
}

// closeQuestion closes n's open question, if it has one, as status
// (expired, superseded or cancelled). With resume, n goes back to the state
// it asked the question in.
func closeQuestion(ctx context.Context, q *db.Queries, n *db.Negotiation, status, actor string, resume bool, now time.Time) error {
	a, err := q.OpenApproval(ctx, n.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := q.CloseApproval(ctx, db.CloseApprovalParams{ID: a.ID, Status: status, Now: now}); err != nil {
		return err
	}
	if err := addEvent(ctx, q, n.ID, event{kind: eventQuestionClosed, actor: actor, approval: a.ID, reason: status}, now); err != nil {
		return err
	}
	if resume {
		return resumeFromQuestion(ctx, q, n, actor, now)
	}
	return nil
}

// resumeFromQuestion moves n from WaitingForYou back to where it was.
func resumeFromQuestion(ctx context.Context, q *db.Queries, n *db.Negotiation, actor string, now time.Time) error {
	if buyer.State(n.State) != buyer.WaitingForYou || n.ResumeState == nil {
		return nil
	}
	back := buyer.State(*n.ResumeState)
	n.State, n.ResumeState = string(back), nil
	if err := setState(ctx, q, n, now); err != nil {
		return err
	}
	return addEvent(ctx, q, n.ID, event{kind: eventState, actor: actor, from: buyer.WaitingForYou, to: back}, now)
}

// wake makes the agent look at n at the latest at.
func wake(ctx context.Context, q *db.Queries, id string, at, now time.Time) error {
	return q.WakeNegotiation(ctx, db.WakeNegotiationParams{ID: id, At: at, Now: now})
}

// NewNegotiation is what starting a negotiation needs: the account, its
// product and the listing as it is now, and the product's rules.
type NewNegotiation struct {
	Account     string
	WatchID     string
	ItemID      string
	SellerID    *int64
	Title       string
	URL         string
	AskingCents *int64
	// UsualCents is the product's usual asking price now: the median of the
	// deal it starts from, nil without one.
	UsualCents *int64
	PriceType  string
	Rules      config.BuyRules
	// DryRun decides but sends nothing.
	DryRun bool
	// Chat and Update: the Telegram chat and update that asked for the start
	// (#79), or 0. The chat must still be the account's, and the update is
	// confirmed with the start.
	Chat, Update int64
	// FromProduct: Rules are the product's Koopregels, and the product's watch
	// must still have the listing. Both are read again in the start's
	// transaction, under a lock on the product, so a change made meanwhile
	// counts (#79).
	FromProduct bool
}

// StartNegotiation starts a negotiation on a listing for an account's own
// product, due for the agent now. An open one for the same listing is
// returned instead, with created false.
func (s *Store) StartNegotiation(ctx context.Context, in NewNegotiation, now time.Time) (id string, created bool, err error) {
	if !uuidPattern.MatchString(in.WatchID) || !uuidPattern.MatchString(in.Account) {
		return "", false, ErrNegotiationProduct
	}
	if !itemIDPattern.MatchString(in.ItemID) || !buyer.TextOK(in.Title, 500) || !buyer.TextOK(in.URL, 2000) || !buyer.TextOK(in.PriceType, 50) {
		return "", false, ErrNegotiationListing
	}
	for _, c := range []*int64{in.AskingCents, in.UsualCents} {
		if c != nil && (*c < 0 || *c > buyer.MaxCents) {
			return "", false, ErrNegotiationListing
		}
	}
	if in.SellerID != nil && *in.SellerID <= 0 {
		in.SellerID = nil
	}
	if !in.Rules.On() {
		return "", false, ErrBuyerRulesOff
	}
	in.DryRun = in.DryRun || s.DryRunStarts
	rules, err := rulesSnapshot(in.Rules)
	if err != nil {
		return "", false, err
	}
	err = s.InTx(ctx, func(q *db.Queries) error {
		// The account first, as an account delete takes it: a start can't
		// slip in after the delete stopped the account's negotiations. Its
		// switch row too, so a stop or a second start waits (#83).
		if err := buyerAllowed(ctx, q, in.Account); err != nil {
			return err
		}
		if err := lockBuyerChat(ctx, q, in.Chat, in.Account); err != nil {
			return err
		}
		// The product, held against its pause until this commits.
		paused, err := q.ShareWatchBuyerPause(ctx, in.WatchID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if paused != nil {
			return ErrBuyerStopped
		}
		if in.SellerID != nil {
			// Takes turns with forget-seller for this seller.
			if err := q.LockSeller(ctx, *in.SellerID); err != nil {
				return err
			}
			skipped, err := q.SkippedSellers(ctx, []int64{*in.SellerID})
			if err != nil {
				return err
			}
			if len(skipped) > 0 {
				return ErrNegotiationSeller
			}
		}
		own, err := q.OwnWatch(ctx, db.OwnWatchParams{ID: in.WatchID, UserID: in.Account})
		if err != nil {
			return err
		}
		if !own {
			return ErrNegotiationProduct
		}
		if in.FromProduct {
			// Takes turns with a save of the Koopregels and an archive.
			stored, err := q.LockWatchBuyRules(ctx, db.LockWatchBuyRulesParams{ID: in.WatchID, Owner: in.Account})
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrListingGone
			}
			if err != nil {
				return err
			}
			current := storedBuyRules(in.WatchID, stored)
			if !current.On() {
				return ErrBuyerRulesOff
			}
			if rules, err = rulesSnapshot(current); err != nil {
				return err
			}
			if _, err := q.WatchListingView(ctx, db.WatchListingViewParams{WatchID: in.WatchID, ItemID: in.ItemID}); errors.Is(err, pgx.ErrNoRows) {
				return ErrListingGone
			} else if err != nil {
				return err
			}
		}
		// One open for this listing is returned; a new one counts (#83).
		if open, err := q.OpenNegotiationOf(ctx, db.OpenNegotiationOfParams{UserID: in.Account, ItemID: in.ItemID}); err == nil {
			id = open.ID
			return confirmUpdate(ctx, q, in.Update, now)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		count, err := q.CountOpenNegotiations(ctx, in.Account)
		if err != nil {
			return err
		}
		if count >= int64(s.limits().Open) {
			return ErrBuyerOpenCap
		}
		n, err := q.StartNegotiation(ctx, db.StartNegotiationParams{UserID: in.Account, WatchID: in.WatchID, ItemID: in.ItemID,
			SellerID: in.SellerID, Title: in.Title, URL: in.URL, AskingCents: in.AskingCents, UsualCents: in.UsualCents, PriceType: in.PriceType,
			Rules: rules, DryRun: in.DryRun, Now: now})
		if errors.Is(err, pgx.ErrNoRows) {
			open, err := q.OpenNegotiationOf(ctx, db.OpenNegotiationOfParams{UserID: in.Account, ItemID: in.ItemID})
			if err != nil {
				return err
			}
			id = open.ID
			return confirmUpdate(ctx, q, in.Update, now)
		}
		if err != nil {
			return err
		}
		id, created = n.ID, true
		if err := addEvent(ctx, q, n.ID, event{kind: eventState, actor: byApp, to: buyer.Found}, now); err != nil {
			return err
		}
		// The first copy of the rules, readable next to later changes.
		if err := addEvent(ctx, q, n.ID, event{kind: eventRules, actor: byApp, data: rules}, now); err != nil {
			return err
		}
		return confirmUpdate(ctx, q, in.Update, now)
	})
	if errors.Is(err, ErrBuyerOpenCap) {
		s.recordCapHit(ctx, in.Account, "open", now)
	}
	return id, created, err
}

// NegotiationView picks which negotiations a list shows.
type NegotiationView string

const (
	ViewOpen     NegotiationView = "open"
	ViewFinished NegotiationView = "finished"
	// ViewWaiting: the open ones with a question for the user that can still
	// be answered (#80).
	ViewWaiting NegotiationView = "waiting"
	// ViewPickups: the open ones with a planned pickup, for the dashboard's
	// Ophalen card (#144).
	ViewPickups NegotiationView = "pickups"
)

// Valid reports whether v is one of the views.
func (v NegotiationView) Valid() bool {
	return v == ViewOpen || v == ViewFinished || v == ViewWaiting || v == ViewPickups
}

// Negotiations returns a page of an account's negotiations in view, newest
// first, from before (a cursor from the last page, or "").
func (s *Store) Negotiations(ctx context.Context, account string, view NegotiationView, before string, now time.Time) (NegotiationList, error) {
	out := NegotiationList{Items: []Negotiation{}}
	if before != "" && !uuidPattern.MatchString(before) {
		return out, ErrNegotiationCursor
	}
	if !uuidPattern.MatchString(account) {
		return out, nil
	}
	rows, err := s.Queries.ListNegotiations(ctx, db.ListNegotiationsParams{UserID: account, Finished: view == ViewFinished, Waiting: view == ViewWaiting, Pickups: view == ViewPickups, Now: now, Before: optional(before), RowLimit: NegotiationPage})
	if err != nil {
		return out, err
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	questions, err := s.Queries.OpenApprovals(ctx, ids)
	if err != nil {
		return out, err
	}
	byNegotiation := map[string]Approval{}
	for _, a := range questions {
		byNegotiation[a.NegotiationID] = approvalView(a, now)
	}
	last, err := s.Queries.LastEvents(ctx, ids)
	if err != nil {
		return out, err
	}
	lastOf := map[string]Event{}
	for _, e := range last {
		lastOf[e.NegotiationID] = eventView(e)
	}
	for _, r := range rows {
		n := negotiationView(db.Negotiation{ID: r.ID, UserID: r.UserID, WatchID: r.WatchID, ItemID: r.ItemID, SellerID: r.SellerID,
			Title: r.Title, URL: r.URL, AskingCents: r.AskingCents, UsualCents: r.UsualCents, PriceType: r.PriceType, State: r.State, ResumeState: r.ResumeState,
			Driver: r.Driver, PausedAt: r.PausedAt, DryRun: r.DryRun, AgreedCents: r.AgreedCents, CreatedAt: r.CreatedAt,
			UpdatedAt: r.UpdatedAt, FinishedAt: r.FinishedAt, AICostMicroUsd: r.AICostMicroUsd,
			PickupAt: r.PickupAt, PickupPlace: r.PickupPlace, PickupSellerName: r.PickupSellerName, PickupDistanceOk: r.PickupDistanceOk}, r.Product)
		if n.Pickup != nil {
			n.Pickup.Failed = r.PickupFailed
		}
		if a, ok := byNegotiation[r.ID]; ok {
			n.Question = &a
		}
		if e, ok := lastOf[r.ID]; ok {
			n.LastEvent = &e
		}
		out.Items = append(out.Items, n)
	}
	if len(rows) == NegotiationPage {
		out.Next = rows[len(rows)-1].ID
	}
	return out, nil
}

// NegotiationDetail returns an account's negotiation with its events, its
// open question and its actions.
func (s *Store) NegotiationDetail(ctx context.Context, account, id string, now time.Time) (NegotiationDetail, error) {
	var out NegotiationDetail
	if !uuidPattern.MatchString(id) || !uuidPattern.MatchString(account) {
		return out, ErrNegotiationNotFound
	}
	r, err := s.Queries.NegotiationOf(ctx, db.NegotiationOfParams{ID: id, UserID: account})
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrNegotiationNotFound
	}
	if err != nil {
		return out, err
	}
	out.Negotiation = negotiationView(db.Negotiation{ID: r.ID, UserID: r.UserID, WatchID: r.WatchID, ItemID: r.ItemID, SellerID: r.SellerID,
		Title: r.Title, URL: r.URL, AskingCents: r.AskingCents, UsualCents: r.UsualCents, PriceType: r.PriceType, State: r.State, ResumeState: r.ResumeState,
		Driver: r.Driver, PausedAt: r.PausedAt, DryRun: r.DryRun, AgreedCents: r.AgreedCents, CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt, FinishedAt: r.FinishedAt, AICostMicroUsd: r.AICostMicroUsd,
		PickupAt: r.PickupAt, PickupPlace: r.PickupPlace, PickupSellerName: r.PickupSellerName, PickupDistanceOk: r.PickupDistanceOk}, r.Product)
	if out.Pickup != nil {
		out.Pickup.Failed = r.PickupFailed
	}
	out.Rules = json.RawMessage(r.Rules)
	events, err := s.Queries.NegotiationEvents(ctx, id)
	if err != nil {
		return out, err
	}
	out.Events = make([]Event, len(events))
	for i, e := range events {
		out.Events[i] = eventView(e)
	}
	if len(events) > 0 {
		out.LastEvent = &out.Events[len(events)-1]
	}
	a, err := s.Queries.OpenApproval(ctx, id)
	if err == nil {
		view := approvalView(a, now)
		out.Question = &view
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	actions, err := s.Queries.NegotiationActions(ctx, id)
	if err != nil {
		return out, err
	}
	out.Actions = make([]Action, len(actions))
	for i, a := range actions {
		out.Actions[i] = actionView(a)
	}
	return out, nil
}

// ClaimedNegotiation is a negotiation a worker claimed for one step.
// ClaimID is the claim's token: only it can apply the step or let go.
type ClaimedNegotiation struct {
	ID          string
	ClaimID     string
	LockedUntil time.Time
	Account     string
	WatchID     string
	ItemID      string
	State       buyer.State
	DryRun      bool
	Rules       config.BuyRules
	// EventSeq is the last event; a step decided on it carries it as SeenSeq.
	EventSeq int64
}

// ClaimNegotiation claims the negotiation that has been due longest for
// lease, or returns ErrNoNegotiation. A question whose time is up is closed
// as expired in the same transaction, and the negotiation goes back to where
// it asked it.
func (s *Store) ClaimNegotiation(ctx context.Context, worker string, now time.Time, lease time.Duration) (ClaimedNegotiation, error) {
	var out ClaimedNegotiation
	if !workerOK(worker, lease) {
		return out, ErrWorker
	}
	err := s.InTx(ctx, func(q *db.Queries) error {
		id, err := q.PickNegotiation(ctx, now)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoNegotiation
		}
		if err != nil {
			return err
		}
		n, err := q.LockNegotiation(ctx, id)
		if err != nil {
			return err
		}
		a, err := q.OpenApproval(ctx, id)
		if err == nil && !a.ExpiresAt.After(now) {
			if err := closeQuestion(ctx, q, &n, "expired", byApp, true, now); err != nil {
				return err
			}
		} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		claimed, err := q.ClaimNegotiation(ctx, db.ClaimNegotiationParams{ID: id, Worker: worker, LockedUntil: now.Add(lease), Now: now})
		if err != nil {
			return err
		}
		out = ClaimedNegotiation{ID: claimed.ID, ClaimID: valueOf(claimed.ClaimID), LockedUntil: valueOf(claimed.LockedUntil),
			Account: claimed.UserID, WatchID: claimed.WatchID, ItemID: claimed.ItemID, State: buyer.State(claimed.State),
			DryRun: claimed.DryRun, Rules: readRules(claimed.ID, claimed.Rules), EventSeq: claimed.EventSeq}
		return nil
	})
	return out, err
}

// ReleaseNegotiation lets a claim go. With next, the agent looks again then
// at the latest (a timer such as "no answer in a day"); anything that woke
// the negotiation during the claim keeps it due sooner.
func (s *Store) ReleaseNegotiation(ctx context.Context, id, claimID string, next *time.Time, now time.Time) error {
	if !uuidPattern.MatchString(id) || !uuidPattern.MatchString(claimID) {
		return ErrClaimLost
	}
	rows, err := s.Queries.ReleaseNegotiation(ctx, db.ReleaseNegotiationParams{ID: id, ClaimID: claimID, Next: next, Now: now})
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrClaimLost
	}
	return nil
}

// lockClaimed locks a negotiation this claim holds and checks that it may
// still take its one step on what it read (seen).
func lockClaimed(ctx context.Context, q *db.Queries, id, claimID string, seen int64, now time.Time) (db.Negotiation, error) {
	if !uuidPattern.MatchString(id) || !uuidPattern.MatchString(claimID) {
		return db.Negotiation{}, ErrClaimLost
	}
	n, err := q.LockClaimedNegotiation(ctx, db.LockClaimedNegotiationParams{ID: id, ClaimID: claimID})
	if errors.Is(err, pgx.ErrNoRows) {
		return n, ErrClaimLost
	}
	if err != nil {
		return n, err
	}
	if valueOf(n.StepClaim) == claimID {
		return n, ErrStepDone
	}
	if err := checkClaim(ctx, q, n, now); err != nil {
		return n, err
	}
	if buyer.State(n.State) == buyer.WaitingForYou {
		return n, ErrQuestionOpen
	}
	if seen > n.EventSeq {
		return n, fmt.Errorf("%w: seen_seq %d is after the last event %d", buyer.ErrInvalidStep, seen, n.EventSeq)
	}
	changed, err := q.WroteAfter(ctx, db.WroteAfterParams{NegotiationID: id, Seq: seen})
	if err != nil {
		return n, err
	}
	if changed {
		return n, ErrThreadChanged
	}
	return n, nil
}

// checkClaim checks, with the time after the lock, that a locked claim still
// holds its negotiation: the lease runs, and it is open, not paused and
// driven by the AI.
func checkClaim(ctx context.Context, q *db.Queries, n db.Negotiation, now time.Time) error {
	at, err := afterLock(ctx, q, now)
	if err != nil {
		return err
	}
	if n.LockedUntil == nil || !n.LockedUntil.After(at) || n.FinishedAt != nil || n.PausedAt != nil || n.Driver != driverAI {
		return ErrClaimLost
	}
	return nil
}

// ApplyStep applies the agent's step for the claim that holds the
// negotiation: its reason, what it sends (queued, or kept as a dry run) and
// its state. One step per claim. With next, the agent looks again then at the
// latest, stored with the step: a worker that crashes after this commit
// doesn't get its negotiation taken again before then, so the step can't be
// taken twice.
func (s *Store) ApplyStep(ctx context.Context, id, claimID string, step buyer.Step, next *time.Time, now time.Time) error {
	if err := step.Validate(); err != nil {
		return err
	}
	if !uuidPattern.MatchString(id) || !uuidPattern.MatchString(claimID) {
		return ErrClaimLost
	}
	var account string
	err := s.InTx(ctx, func(q *db.Queries) error {
		who, err := q.NegotiationAccount(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrClaimLost
		}
		if err != nil {
			return err
		}
		account = who.UserID
		// The account and its switch before the negotiation (#83): what goes
		// out waits for a stop, and the caps count one step at a time.
		if len(step.Send) > 0 || step.To == buyer.Agreed {
			if err := buyerAllowed(ctx, q, account); err != nil {
				return err
			}
		}
		n, err := lockClaimed(ctx, q, id, claimID, step.SeenSeq, now)
		if err != nil {
			return err
		}
		if err := checkSpend(ctx, q, &n, step, now); err != nil {
			return err
		}
		disclose, err := s.disclosure(ctx, q, &n)
		if err != nil {
			return err
		}
		// The maxes the step ran under, so the log shows what let it go even
		// after the rules change.
		rules := readRules(n.ID, n.Rules)
		rule, err := json.Marshal(map[string]any{"rule": RuleAuto, "mode": rules.Mode, "max": rules.Price.MaxCents, "bid_max": rules.BidListings.MaxCents})
		if err != nil {
			return err
		}
		if err := applyStep(ctx, q, &n, claimID, "step:"+claimID, step, byAI, rule, disclose, now); err != nil {
			return err
		}
		if next != nil {
			if err := wake(ctx, q, id, *next, now); err != nil {
				return err
			}
		}
		return q.MarkStepApplied(ctx, db.MarkStepAppliedParams{ID: id, ClaimID: claimID, Now: now})
	})
	if errors.Is(err, ErrBuyerSpendCap) {
		s.recordCapHit(ctx, account, "spend", now)
	}
	return err
}

// applyStep applies a validated step to n: the agent's reason, with rule
// (the JSON of what allowed it, for the log), the actions it queues (keys
// keyPrefix:0, :1, …) and its state, changed by actor (the agent, or the
// user who said yes). disclose, when not "", goes under the step's first
// message: the AI says it is one (#71).
func applyStep(ctx context.Context, q *db.Queries, n *db.Negotiation, stepID, keyPrefix string, step buyer.Step, actor string, rule []byte, disclose string, now time.Time) error {
	if step.To != "" && !buyer.CanMove(buyer.State(n.State), step.To) {
		return ErrNegotiationNotAllowed
	}
	if step.Reason != "" || !n.DryRun && (len(step.Send) > 0 || step.To != "") {
		if err := addEvent(ctx, q, n.ID, event{kind: eventReason, actor: byAI, reason: step.Reason, data: rule}, now); err != nil {
			return err
		}
	}
	for i, send := range step.Send {
		var amount *int64
		if send.AmountCents > 0 {
			amount = &send.AmountCents
		}
		text := send.Text
		if send.Kind == buyer.SendMessage && disclose != "" {
			text, disclose = text+"\n\n"+disclose, ""
		}
		if err := queueAction(ctx, q, n, fmt.Sprintf("%s:%d", keyPrefix, i), stepID, i, send.Kind, text, amount, byAI, now); err != nil {
			return err
		}
	}
	if step.Pickup != nil {
		if err := setPickup(ctx, q, n, stepID, step, actor, now); err != nil {
			return err
		}
	}
	if step.To != "" {
		return move(ctx, q, n, step.To, step.AgreedCents, actor, step.Reason, now)
	}
	return nil
}

// UpdateRules gives the claimed negotiation the rules its product has now,
// when they changed, with a "rules" event holding the new copy: a change
// counts from the next step (#76). It doesn't use the claim's step.
func (s *Store) UpdateRules(ctx context.Context, id, claimID string, rules config.BuyRules, now time.Time) (bool, error) {
	b, err := rulesSnapshot(rules)
	if err != nil {
		return false, err
	}
	changed := false
	err = s.InTx(ctx, func(q *db.Queries) error {
		if !uuidPattern.MatchString(id) || !uuidPattern.MatchString(claimID) {
			return ErrClaimLost
		}
		n, err := q.LockClaimedNegotiation(ctx, db.LockClaimedNegotiationParams{ID: id, ClaimID: claimID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrClaimLost
		}
		if err != nil {
			return err
		}
		if err := checkClaim(ctx, q, n, now); err != nil {
			return err
		}
		rows, err := q.SetNegotiationRules(ctx, db.SetNegotiationRulesParams{ID: id, Rules: b, Now: now})
		if err != nil || rows == 0 {
			return err
		}
		changed = true
		return addEvent(ctx, q, id, event{kind: eventRules, actor: byApp, data: b}, now)
	})
	return changed, err
}

// Incoming is a seller's message or bid, as the inbox reader (#75) found it.
type Incoming struct {
	// Kind is message or bid.
	Kind        buyer.SendKind
	Text        string
	AmountCents int64
	// ExternalID is Marktplaats' ID for it, so reading it twice stores it once.
	ExternalID string
}

// MaxIncomingText is the longest seller's message that is stored.
const MaxIncomingText = 10000

// RecordIncoming adds a seller's message or bid to a negotiation. It closes
// an open question, which the seller's new words may change (the agent asks
// again), moves a negotiation that was only contacted to negotiating, and
// wakes the agent. It reports whether it was new.
func (s *Store) RecordIncoming(ctx context.Context, id string, in Incoming, now time.Time) (bool, error) {
	kind := ""
	var amount *int64
	switch in.Kind {
	case buyer.SendMessage:
		if strings.TrimSpace(in.Text) == "" || !buyer.TextOK(in.Text, MaxIncomingText) || in.AmountCents != 0 {
			return false, fmt.Errorf("%w: a seller's message has a text of at most %d characters", buyer.ErrInvalidStep, MaxIncomingText)
		}
		kind = eventMessageIn
	case buyer.SendBid:
		if in.AmountCents <= 0 || in.AmountCents > buyer.MaxCents || !buyer.TextOK(in.Text, MaxIncomingText) {
			return false, fmt.Errorf("%w: a seller's bid has an amount from 1 cent to €100,000", buyer.ErrInvalidStep)
		}
		kind, amount = eventBidIn, &in.AmountCents
	default:
		return false, fmt.Errorf("%w: a seller sends a message or a bid, not %q", buyer.ErrInvalidStep, in.Kind)
	}
	// Marktplaats gives every message and bid an ID; it is what stores one
	// read twice once.
	if strings.TrimSpace(in.ExternalID) == "" || !buyer.TextOK(in.ExternalID, 200) {
		return false, fmt.Errorf("%w: a seller's message or bid needs Marktplaats' ID for it", buyer.ErrInvalidStep)
	}
	if !uuidPattern.MatchString(id) {
		return false, ErrNegotiationNotFound
	}
	added := false
	err := s.InTx(ctx, func(q *db.Queries) error {
		n, err := q.LockNegotiation(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNegotiationNotFound
		}
		if err != nil {
			return err
		}
		if in.ExternalID != "" {
			seen, err := q.EventWithExternalID(ctx, db.EventWithExternalIDParams{NegotiationID: id, ExternalID: &in.ExternalID})
			if err != nil || seen {
				return err
			}
		}
		added = true
		if err := addEvent(ctx, q, id, event{kind: kind, actor: bySeller, body: in.Text, amount: amount, externalID: in.ExternalID}, now); err != nil {
			return err
		}
		if buyer.State(n.State).Final() {
			return nil
		}
		if err := closeQuestion(ctx, q, &n, "superseded", byApp, true, now); err != nil {
			return err
		}
		// The seller answered: negotiating, through contacted when our first
		// message isn't marked sent yet.
		if buyer.State(n.State) == buyer.Found {
			if err := move(ctx, q, &n, buyer.Contacted, 0, byApp, ReasonSellerAnswered, now); err != nil {
				return err
			}
		}
		if buyer.State(n.State) == buyer.Contacted {
			if err := move(ctx, q, &n, buyer.Negotiating, 0, byApp, ReasonSellerAnswered, now); err != nil {
				return err
			}
		}
		return wake(ctx, q, id, now, now)
	})
	return added, err
}

// control runs change on an account's own open negotiation, locked. Stopping
// the AI (pause, cancel) is always allowed.
func (s *Store) control(ctx context.Context, account, id string, now time.Time, change func(q *db.Queries, n *db.Negotiation) error) error {
	return s.controlAs(ctx, account, id, false, change)
}

// controlBuyer is control for what lets the AI or the user go on (resume,
// take over, hand back): the account must still be allowed the AI buyer.
func (s *Store) controlBuyer(ctx context.Context, account, id string, now time.Time, change func(q *db.Queries, n *db.Negotiation) error) error {
	return s.controlAs(ctx, account, id, true, change)
}

func (s *Store) controlAs(ctx context.Context, account, id string, buyerOnly bool, change func(q *db.Queries, n *db.Negotiation) error) error {
	if !uuidPattern.MatchString(id) || !uuidPattern.MatchString(account) {
		return ErrNegotiationNotFound
	}
	return s.InTx(ctx, func(q *db.Queries) error {
		// The account's row before the negotiation's, as an account delete
		// takes them.
		if buyerOnly {
			if err := buyerAllowed(ctx, q, account); err != nil {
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
		return change(q, &n)
	})
}

// stopAI closes n's open question and cancels what the AI queued and didn't
// send yet: the user pauses it or takes over. An action that is being sent
// finishes.
func stopAI(ctx context.Context, q *db.Queries, n *db.Negotiation, now time.Time) error {
	if err := closeQuestion(ctx, q, n, "cancelled", byUser, true, now); err != nil {
		return err
	}
	_, err := q.CancelPendingActions(ctx, db.CancelPendingActionsParams{NegotiationID: n.ID, AIOnly: true, Now: now})
	return err
}

// PauseNegotiation stops the AI in an account's negotiation until
// ResumeNegotiation. Pausing a paused one does nothing.
func (s *Store) PauseNegotiation(ctx context.Context, account, id string, now time.Time) error {
	return s.control(ctx, account, id, now, func(q *db.Queries, n *db.Negotiation) error {
		_, err := pause(ctx, q, n, now)
		return err
	})
}

// ResumeNegotiation lets a paused negotiation go on, and wakes the agent.
func (s *Store) ResumeNegotiation(ctx context.Context, account, id string, now time.Time) error {
	return s.controlBuyer(ctx, account, id, now, func(q *db.Queries, n *db.Negotiation) error {
		if n.PausedAt == nil {
			return nil
		}
		// A stop, the product's pause or the stop for everyone still holds
		// it: those resume it (#83).
		held, err := heldBy(ctx, q, *n)
		if err != nil {
			return err
		}
		if held != "" {
			return ErrBuyerStopped
		}
		if err := q.SetNegotiationPause(ctx, db.SetNegotiationPauseParams{ID: n.ID, Now: now}); err != nil {
			return err
		}
		if err := addEvent(ctx, q, n.ID, event{kind: eventResumed, actor: byUser}, now); err != nil {
			return err
		}
		return wake(ctx, q, n.ID, now, now)
	})
}

// TakeOverNegotiation lets the user drive: the AI stops, and what the user
// writes (#80) is sent as theirs.
func (s *Store) TakeOverNegotiation(ctx context.Context, account, id string, now time.Time) error {
	return s.controlBuyer(ctx, account, id, now, func(q *db.Queries, n *db.Negotiation) error {
		if n.Driver == driverUser {
			return nil
		}
		if err := stopAI(ctx, q, n, now); err != nil {
			return err
		}
		if err := q.SetNegotiationControl(ctx, db.SetNegotiationControlParams{ID: n.ID, PausedAt: n.PausedAt, Driver: driverUser, Now: now}); err != nil {
			return err
		}
		return addEvent(ctx, q, n.ID, event{kind: eventTakenOver, actor: byUser}, now)
	})
}

// HandBackNegotiation gives the negotiation back to the AI, which reads the
// thread again.
func (s *Store) HandBackNegotiation(ctx context.Context, account, id string, now time.Time) error {
	return s.controlBuyer(ctx, account, id, now, func(q *db.Queries, n *db.Negotiation) error {
		if n.Driver == driverAI {
			return nil
		}
		if err := q.SetNegotiationControl(ctx, db.SetNegotiationControlParams{ID: n.ID, PausedAt: n.PausedAt, Driver: driverAI, Now: now}); err != nil {
			return err
		}
		if err := addEvent(ctx, q, n.ID, event{kind: eventHandedBack, actor: byUser}, now); err != nil {
			return err
		}
		return wake(ctx, q, n.ID, now, now)
	})
}

// CancelNegotiation ends an account's negotiation as cancelled.
func (s *Store) CancelNegotiation(ctx context.Context, account, id string, now time.Time) error {
	return s.control(ctx, account, id, now, func(q *db.Queries, n *db.Negotiation) error {
		return move(ctx, q, n, buyer.Cancelled, 0, byUser, "", now)
	})
}

// stopNegotiations ends every open negotiation of an account as stopped,
// with reason. The caller's transaction holds the account.
func stopNegotiations(ctx context.Context, q *db.Queries, user, reason string, now time.Time) error {
	ids, err := q.OpenNegotiationsOfUser(ctx, user)
	if err != nil {
		return err
	}
	for _, id := range ids {
		n, err := q.LockNegotiation(ctx, id)
		if err != nil {
			return err
		}
		if buyer.State(n.State).Final() {
			continue
		}
		if err := move(ctx, q, &n, buyer.Stopped, 0, byApp, reason, now); err != nil {
			return err
		}
	}
	return nil
}

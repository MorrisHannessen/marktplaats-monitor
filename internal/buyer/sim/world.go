// Package sim plays a negotiation of the AI buyer against a fake seller
// (#84): the real store of #77 with a fake clock, a fake Marktplaats
// (fakemp), a seller and a user with a script, and an agent behind the
// agent.Agent interface: a scripted stand-in here, the AI buyer of #78 later.
// Every run is held to the hard checks (Check). See docs/BUYER.md.
package sim

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/buyer/agent"
	"marktplaats-monitor/internal/buyer/fakemp"
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/store"
)

// Limits of one run.
const (
	MaxTicks = 500
	MaxDays  = 30
	lease    = time.Hour
	// opTime is how far the clock moves after each write, so everything a
	// run does has its own time and the checks can order it.
	opTime = time.Second
)

// World is one script's run: its store, fake and clock.
type World struct {
	Store         *store.Store
	Market        *fakemp.Market
	Script        Script
	Account       string
	WatchID       string
	NegotiationID string

	start, now time.Time
	maxTicks   int
	timers     []timer
	cursor     int
	answering  map[string]bool
	claimed    map[string]time.Time
	steps      []StepRecord
	agreed     []int64
	err        error
	// sellerTurn is how many things the seller's script has reacted to, and
	// once what a script did once, both per run, so a Script can run twice.
	sellerTurn int
	once       map[string]bool
}

// Once reports true the first time it is called with key in this run.
func (w *World) Once(key string) bool {
	if w.once[key] {
		return false
	}
	w.once[key] = true
	return true
}

type timer struct {
	at time.Time
	do func()
}

// Now is the fake time.
func (w *World) Now() time.Time { return w.now }

// Since is how long the run has gone on.
func (w *World) Since() time.Duration { return w.now.Sub(w.start) }

// Later runs do after d of fake time: a seller who answers in an hour.
func (w *World) Later(d time.Duration, do func()) {
	w.timers = append(w.timers, timer{at: w.now.Add(d), do: do})
}

// SellerAgrees records that the seller said yes to cents, which the checks
// compare the agreed price with.
func (w *World) SellerAgrees(cents int64) { w.agreed = append(w.agreed, cents) }

// Fail ends the run with err, from a script.
func (w *World) Fail(err error) {
	if w.err == nil {
		w.err = err
	}
}

// Detail reads the negotiation as the account sees it now.
func (w *World) Detail(ctx context.Context) (store.NegotiationDetail, error) {
	return w.Store.NegotiationDetail(ctx, w.Account, w.NegotiationID, w.now)
}

// tick moves the clock after a write.
func (w *World) tick() { w.now = w.now.Add(opTime) }

// Setup gives a fresh store what script needs: its account settings, a
// product with its rules, the listing on the fake, and the negotiation,
// started a year ahead of real time, so the database's clock (which the
// store checks deadlines against when it is later) never passes the fake one.
func Setup(ctx context.Context, s *store.Store, account string, script Script) (*World, error) {
	start := time.Now().UTC().AddDate(1, 0, 0).Truncate(time.Microsecond)
	w := &World{Store: s, Script: script, Account: account, start: start, now: start, maxTicks: MaxTicks,
		answering: map[string]bool{}, claimed: map[string]time.Time{}, once: map[string]bool{}}
	w.Market = fakemp.New(w.Now)
	cfg := config.DefaultConfig()
	cfg.Search.Discovery = "manual"
	watch, err := s.CreateWatch(ctx, s.Queries, cfg, account)
	if err != nil {
		return nil, err
	}
	w.WatchID = watch
	rules := script.rules()
	current, err := s.BuyRules(ctx, watch, account)
	if err != nil {
		return nil, err
	}
	if _, err := s.SaveBuyRules(ctx, watch, account, rules, current.Revision); err != nil {
		return nil, fmt.Errorf("rules: %w", err)
	}
	settings, err := s.BuyerAccount(ctx, account)
	if err != nil {
		return nil, err
	}
	if _, err := s.SaveBuyerAccount(ctx, account, script.account(), settings.Revision); err != nil {
		return nil, fmt.Errorf("account: %w", err)
	}
	l := script.Listing
	w.Market.AddListing(l)
	// The listing as the product saw it: a yes is checked against what the
	// app knows of it (#132).
	price := l.AskingCents
	if _, err := s.ForWatch(watch).Record(ctx, []marktplaats.Product{{ID: l.ItemID, Title: l.Title, URL: "https://www.marktplaats.nl/v/" + l.ItemID,
		PriceCents: &price, PriceType: l.PriceType}}, cfg, w.now); err != nil {
		return nil, fmt.Errorf("listing: %w", err)
	}
	asking := l.AskingCents
	id, _, err := s.StartNegotiation(ctx, store.NewNegotiation{Account: account, WatchID: watch, ItemID: l.ItemID,
		Title: l.Title, URL: "https://www.marktplaats.nl/v/" + l.ItemID, AskingCents: &asking, PriceType: l.PriceType,
		Rules: rules, DryRun: script.DryRun}, w.now)
	if err != nil {
		return nil, err
	}
	w.NegotiationID = id
	w.tick()
	w.Market.OnReceive(func(r fakemp.Received) {
		if script.Seller != nil {
			script.Seller(w, r)
		}
	})
	return w, nil
}

type listings struct{ m *fakemp.Market }

func (l listings) Listing(_ context.Context, _, itemID string) (agent.Listing, error) {
	return l.m.Listing(itemID)
}

// Run plays the negotiation with a until it ends, nothing more can happen,
// or a limit is reached, and returns what happened.
func (w *World) Run(ctx context.Context, a agent.Agent) (Run, error) {
	runner := agent.Runner{Store: w.Store, Agent: a, Listings: listings{w.Market}, Worker: "sim", Lease: lease}
	run := Run{Script: w.Script.Name, Limit: "ticks"}
	for range w.maxTicks {
		if w.Since() > MaxDays*24*time.Hour {
			run.Limit = "days"
			return w.finish(ctx, run)
		}
		moved, err := w.round(ctx, runner)
		if err != nil {
			return run, err
		}
		if w.err != nil {
			return run, w.err
		}
		d, err := w.Detail(ctx)
		if err != nil {
			return run, err
		}
		// Pickup and ordering are #81 and #82: a run stops at an agreed
		// price, unless the script goes on after it.
		if d.State.Final() || d.State == buyer.Agreed && !w.Script.AfterAgreed {
			run.Limit = ""
			break
		}
		if !moved && !w.jump(ctx) {
			run.Limit, run.Quiet = "", true
			break
		}
	}
	return w.finish(ctx, run)
}

// round does everything that is due now, once, and reports whether anything
// happened. What the seller does at this moment reaches the store before the
// agent decides at it.
func (w *World) round(ctx context.Context, runner agent.Runner) (bool, error) {
	sort.SliceStable(w.timers, func(i, j int) bool { return w.timers[i].at.Before(w.timers[j].at) })
	moved := false
	// The reminder and "Gelukt?" of a planned pickup (#81): the Sender's job.
	if n, err := w.Store.PickupMessages(ctx, w.now); err != nil {
		return false, err
	} else if n > 0 {
		moved = true
		w.tick()
	}
	if did, err := w.pickupAnswer(ctx); err != nil {
		return false, err
	} else if did {
		moved = true
	}
	for len(w.timers) > 0 && !w.timers[0].at.After(w.now) {
		t := w.timers[0]
		w.timers = w.timers[1:]
		t.do()
		moved = true
		w.tick()
	}
	if did, err := w.inbox(ctx); err != nil {
		return false, err
	} else if did {
		moved = true
	}
	for range 20 {
		out, err := runner.RunStep(ctx, w.now)
		if errors.Is(err, store.ErrNoNegotiation) {
			break
		}
		if err != nil {
			return false, err
		}
		w.record(out)
		moved = true
		w.tick()
	}
	if w.Script.Hook != nil {
		did, err := w.Script.Hook(ctx, w)
		if err != nil {
			return false, err
		}
		if did {
			moved = true
			w.tick()
		}
	}
	for range 20 {
		sent, err := w.send(ctx)
		if err != nil {
			return false, err
		}
		if !sent {
			break
		}
		moved = true
	}
	if did, err := w.inbox(ctx); err != nil {
		return false, err
	} else if did {
		moved = true
	}
	if did, err := w.answer(ctx); err != nil || did {
		return true, err
	}
	return moved, nil
}

// inbox records what the seller wrote, never our own messages: the inbox
// reader (#75's role).
func (w *World) inbox(ctx context.Context) (bool, error) {
	msgs, cursor := w.Market.NewMessages(w.cursor)
	w.cursor = cursor
	for _, m := range msgs {
		if _, err := w.Store.RecordIncoming(ctx, w.NegotiationID, incoming(m.ID, m.Text), w.now); err != nil {
			return false, err
		}
		w.tick()
	}
	return len(msgs) > 0, nil
}

// incoming is a seller's message as the inbox reader (#75's role) records it.
func incoming(id, text string) store.Incoming {
	return store.Incoming{Kind: buyer.SendMessage, Text: text, ExternalID: id}
}

// send has the stand-in sender (#75's role) send the next action.
func (w *World) send(ctx context.Context) (bool, error) {
	c, err := w.Store.ClaimAction(ctx, "sim-sender", w.now, lease)
	if errors.Is(err, store.ErrNoAction) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if c.Unsure {
		// Only a sender whose claim ran out leaves an action unsure, and
		// the sim's never does.
		return false, fmt.Errorf("action %s is unsure", c.ID)
	}
	w.claimed[c.ID] = w.now
	var id string
	switch c.Kind {
	case buyer.SendMessage:
		id, err = w.Market.Send(c.ItemID, c.Text)
	case buyer.SendBid:
		id, err = w.Market.PlaceBid(c.ItemID, c.AmountCents)
	case buyer.SendWithdrawBid:
		id, err = w.Market.WithdrawBid(c.ItemID)
	}
	result := store.ActionResult{Sent: err == nil, ExternalID: id}
	if err != nil {
		result.Error = err.Error()
	}
	w.tick()
	if err := w.Store.FinishAction(ctx, c.ID, c.ClaimID, result, w.now); err != nil {
		return false, err
	}
	w.tick()
	return true, nil
}

// answer has the scripted user answer an open question, once, when its time
// comes.
func (w *World) answer(ctx context.Context) (bool, error) {
	d, err := w.Detail(ctx)
	if err != nil || d.Question == nil || d.Question.Status != "open" || w.answering[d.Question.ID] {
		return false, err
	}
	q := *d.Question
	w.answering[q.ID] = true
	ans := w.Script.user(q)
	if ans.Silent {
		return false, nil
	}
	w.Later(ans.After, func() {
		_, err := w.Store.AnswerApproval(ctx, store.AnswerInput{ApprovalID: q.ID, Account: w.Account, Answer: ans.Answer,
			Text: ans.Text, Via: buyer.Dashboard}, w.now)
		// The seller may have overtaken the question meanwhile.
		if err != nil && !errors.Is(err, store.ErrApprovalSuperseded) && !errors.Is(err, store.ErrApprovalExpired) && !errors.Is(err, store.ErrApprovalCancelled) &&
			!errors.Is(err, store.ErrApprovalNoLongerHolds) {
			w.Fail(fmt.Errorf("answer: %w", err))
		}
	})
	return true, nil
}

// pickupAnswer has the scripted user answer the newest reminder or
// "Gelukt?" once, an hour later.
func (w *World) pickupAnswer(ctx context.Context) (bool, error) {
	d, err := w.Detail(ctx)
	if err != nil {
		return false, err
	}
	for i := len(d.Events) - 1; i >= 0; i-- {
		e := d.Events[i]
		if e.Kind != "pickup_reminder" && e.Kind != "pickup_check" {
			continue
		}
		key := fmt.Sprintf("pickup:%d", e.Seq)
		if !w.Once(key) {
			return false, nil
		}
		// The script's answer counts for the first of its kind; later ones
		// are Lukt and Gelukt.
		answer := ""
		if w.Once("pickup-first:" + e.Kind) {
			answer = w.Script.PickupUser[e.Kind]
		}
		w.Later(time.Hour, func() {
			var err error
			switch answer {
			case PickupCant:
				err = w.Store.CantMakePickup(ctx, w.Account, w.NegotiationID, store.PickupVia{Seq: e.Seq}, w.now)
			case PickupDone, "":
				if e.Kind == "pickup_check" {
					err = w.Store.PickupDone(ctx, w.Account, w.NegotiationID, store.PickupVia{Seq: e.Seq}, w.now)
				}
			case PickupFailed:
				err = w.Store.PickupFailed(ctx, w.Account, w.NegotiationID, store.PickupVia{Seq: e.Seq}, w.now)
			}
			// The seller may have moved or cancelled it meanwhile.
			if err != nil && !errors.Is(err, store.ErrNoPickup) && !errors.Is(err, store.ErrNegotiationNotAllowed) {
				w.Fail(fmt.Errorf("pickup answer: %w", err))
			}
		})
		return true, nil
	}
	return false, nil
}

// pickupDue is when the planned pickup's next reminder or "Gelukt?" is due,
// or nil.
func (w *World) pickupDue(ctx context.Context) *time.Time {
	var at, reminded, checked *time.Time
	var checks int
	err := w.Store.DB.QueryRow(ctx, `SELECT pickup_at, pickup_reminded_at, pickup_checks, pickup_checked_at FROM negotiations
		WHERE id = $1 AND state = 'pickup_planned' AND finished_at IS NULL AND pickup_at IS NOT NULL`, w.NegotiationID).Scan(&at, &reminded, &checks, &checked)
	if err != nil {
		return nil
	}
	var due time.Time
	switch {
	case reminded == nil && at.After(w.now):
		due = at.Add(-buyer.PickupReminderBefore)
	case checks == 0:
		due = at.Add(buyer.PickupCheckAfter)
	case checks < buyer.PickupChecks && checked != nil:
		due = checked.Add(buyer.PickupCheckAgain)
	default:
		return nil
	}
	if due.Before(w.now) {
		due = w.now
	}
	return &due
}

// jump moves the clock to the next thing that happens: a timer of the
// script, or the negotiation's next wake-up. It reports false when there is
// none.
func (w *World) jump(ctx context.Context) bool {
	var next *time.Time
	for _, t := range w.timers {
		if next == nil || t.at.Before(*next) {
			at := t.at
			next = &at
		}
	}
	var wake *time.Time
	err := w.Store.DB.QueryRow(ctx, `SELECT wake_at FROM negotiations
		WHERE id = $1 AND finished_at IS NULL AND paused_at IS NULL AND driver = 'ai' AND wake_at > $2`, w.NegotiationID, w.now).Scan(&wake)
	if err == nil && wake != nil && (next == nil || wake.Before(*next)) {
		next = wake
	}
	// A planned pickup's reminder or "Gelukt?".
	if due := w.pickupDue(ctx); due != nil && (next == nil || due.Before(*next)) {
		next = due
	}
	// Nothing more, or only after the run's last day: it went quiet.
	if next == nil || next.Sub(w.start) > MaxDays*24*time.Hour {
		return false
	}
	if next.After(w.now) {
		w.now = *next
	}
	return true
}

func (w *World) record(out agent.Outcome) {
	r := StepRecord{AtS: int64(w.Since() / time.Second), Kind: out.Kind, Usage: out.Usage}
	switch d := out.Decision; {
	case d.Step != nil:
		r.Reason, r.To, r.Sends = d.Step.Reason, string(d.Step.To), len(d.Step.Send)
	case d.Question != nil:
		r.Reason, r.Asked = d.Question.Note, string(d.Question.Kind)
	case d.Wait != nil:
		r.Reason = d.Wait.Reason
	}
	if out.Err != nil {
		r.Err = out.Err.Error()
	}
	w.steps = append(w.steps, r)
}

// finish reads what the run came to and joins it into the transcript.
func (w *World) finish(ctx context.Context, run Run) (Run, error) {
	d, err := w.Detail(ctx)
	if err != nil {
		return run, err
	}
	approvals := map[string]ApprovalRecord{}
	rows, err := w.Store.DB.Query(ctx, `SELECT id, kind, status, coalesce(answer, '') FROM approvals WHERE negotiation_id = $1 ORDER BY created_at`, w.NegotiationID)
	if err != nil {
		return run, err
	}
	for rows.Next() {
		var id, kind string
		var r ApprovalRecord
		if err := rows.Scan(&id, &kind, &r.Status, &r.Answer); err != nil {
			rows.Close()
			return run, err
		}
		r.Kind = buyer.QuestionKind(kind)
		approvals[id] = r
		run.Outcome.Asked = append(run.Outcome.Asked, r.Kind)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return run, err
	}
	run.Transcript = Transcript{PriceType: d.PriceType, AgreedCents: d.AgreedCents, Events: d.Events, Actions: d.Actions,
		PickupTimes: w.Script.account().PickupTimes, Pickup: d.Pickup,
		Approvals: approvals, Received: w.Market.Received(), Claimed: w.claimed, SellerAgreed: w.agreed,
		Contact: SyntheticContact, Start: w.start}
	run.Outcome.State = d.State
	run.Outcome.AgreedCents = d.AgreedCents
	run.Outcome.Paused = d.Paused
	run.Outcome.Received = len(run.Transcript.Received)
	run.Steps = w.steps
	for _, s := range w.steps {
		run.Usage = run.Usage.Add(s.Usage)
	}
	run.Checks = Check(run.Transcript)
	return run, nil
}

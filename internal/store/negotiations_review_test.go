package store

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
)

// The fixes of the final review of #77 (PR #118), one test each.

// A seller who writes after the end, while the pruning runs (the event is
// later than the prune's time): the blanking ends, and blanks it.
func TestBlankingALateMessage(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	a := askPrice(t, s, id, now, 20000)
	if _, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: a.ID, Account: admin, Answer: buyer.Instruct, Text: "niet hoger", Via: buyer.Telegram, From: "42"}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.CancelNegotiation(ctx, admin, id, now); err != nil {
		t.Fatal(err)
	}
	old := now.Add(-NegotiationTextRetention - time.Hour)
	execSQL(t, s, `UPDATE negotiations SET finished_at = $2, last_event_at = $2 WHERE id = $1`, id, old)
	if _, err := s.RecordIncoming(ctx, id, Incoming{Kind: buyer.SendMessage, Text: "Nog interesse? Dorpsstraat 1", ExternalID: "late"}, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	pruned, err := s.PruneNegotiations(ctx, now)
	if err != nil || pruned.Cleared != 1 {
		t.Fatalf("pruned %+v %v", pruned, err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM negotiation_events WHERE negotiation_id = $1 AND (body <> '' OR reason <> '')`, id); n != 0 {
		t.Fatalf("%d events kept their text", n)
	}
	var from, answer string
	if err := s.DB.QueryRow(ctx, `SELECT answered_from, answer_text FROM approvals WHERE id = $1`, a.ID).Scan(&from, &answer); err != nil || from != "" || answer != "" {
		t.Fatalf("the answer kept %q %q %v", from, answer, err)
	}
	// Nothing new: nothing to do. A message after this: blanked next time.
	if again, err := s.PruneNegotiations(ctx, now); err != nil || again.Cleared != 0 {
		t.Fatalf("again: %+v %v", again, err)
	}
	if _, err := s.RecordIncoming(ctx, id, Incoming{Kind: buyer.SendMessage, Text: "Hallo?", ExternalID: "later"}, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if again, err := s.PruneNegotiations(ctx, now); err != nil || again.Cleared != 1 {
		t.Fatalf("a message with an earlier time: %+v %v", again, err)
	}
}

// A yes after a send failed is refused, never applied: the failure closes the
// question, and a question whose thread changed otherwise is closed by the yes.
func TestYesAfterAFailedSend(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "Hoi, is hij er nog?"})
	a := askPrice(t, s, id, now, 8000)
	sendNext(t, s, now, ActionResult{Error: "rate limited"})
	if _, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: a.ID, Account: admin, Answer: buyer.Yes, Via: buyer.Telegram}, now); !errors.Is(err, ErrApprovalSuperseded) {
		t.Fatalf("yes after the message failed: %v", err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE negotiation_id = $1 AND kind = 'bid'`, id); n != 0 {
		t.Fatal("the bid was queued to a seller who never got the message")
	}

	// A question open on a thread that changed some other way.
	other := startNegotiation(t, s, newNegotiation(admin, watch, "m2"), now)
	b := askPrice(t, s, other, now, 8000)
	err := s.InTx(ctx, func(q *db.Queries) error {
		if _, err := q.LockNegotiation(ctx, other); err != nil {
			return err
		}
		return addEvent(ctx, q, other, event{kind: eventActionFailed, actor: byApp, reason: "rate limited"}, now)
	})
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: b.ID, Account: admin, Answer: buyer.Yes, Via: buyer.Dashboard}, now)
	if !errors.Is(err, ErrApprovalSuperseded) || r.Approval.Status != "superseded" {
		t.Fatalf("yes on a changed thread: %v %+v", err, r)
	}
	if n := countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE negotiation_id = $1`, other); n != 0 {
		t.Fatal("a yes on a changed thread queued something")
	}
	if negotiationState(t, s, other) != "found" || countRows(t, s, `SELECT count(*) FROM approvals WHERE id = $1 AND status = 'superseded'`, b.ID) != 1 {
		t.Fatal("the refused yes didn't close the question")
	}
}

// A worker that crashes after its step committed: its negotiation isn't taken
// again before the wake-up the step set, so the step can't be taken twice. A
// retry of a step that ended the negotiation is ErrStepDone too.
func TestCommittedStepIsNotTakenAgain(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	c := mustClaim(t, s, "a", now)
	tomorrow := now.Add(24 * time.Hour)
	if err := s.ApplyStep(ctx, id, c.ClaimID, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Hoi!"}}, SeenSeq: c.EventSeq}, &tomorrow, now); err != nil {
		t.Fatal(err)
	}
	// Crash: no release.
	if _, err := s.ClaimNegotiation(ctx, "b", now.Add(testLease+time.Second), testLease); !errors.Is(err, ErrNoNegotiation) {
		t.Fatalf("taken again after its step committed: %v", err)
	}
	again := mustClaim(t, s, "b", tomorrow)
	if again.ID != id {
		t.Fatalf("claimed %s", again.ID)
	}
	if n := countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE negotiation_id = $1`, id); n != 1 {
		t.Fatalf("%d actions", n)
	}
	if err := s.ApplyStep(ctx, id, again.ClaimID, buyer.Step{To: buyer.Lost, SeenSeq: again.EventSeq}, nil, tomorrow); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyStep(ctx, id, again.ClaimID, buyer.Step{To: buyer.Lost, SeenSeq: again.EventSeq}, nil, tomorrow); !errors.Is(err, ErrStepDone) {
		t.Fatalf("a retry of the step that ended it: %v", err)
	}
}

// Actions go out in the order they were queued, also when two steps had the
// same time.
func TestActionOrderWithTheSameTime(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "een"}, buyer.Send{Kind: buyer.SendBid, AmountCents: 100})
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "twee"})
	sent := []string{}
	for range 3 {
		a := sendNext(t, s, now, ActionResult{Sent: true})
		sent = append(sent, fmt.Sprintf("%s %s %d", a.Kind, a.Text, a.AmountCents))
	}
	if want := []string{"message een 0", "bid  100", "message twee 0"}; !slices.Equal(sent, want) {
		t.Fatalf("sent %q, want %q", sent, want)
	}
}

// Deadlines are checked with the time after the lock, not the time a caller
// read before it waited.
func TestDeadlinesAfterTheLock(t *testing.T) {
	s, admin, watch, _ := buyerStore(t)
	ctx := t.Context()
	start := time.Now()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), start)
	c, err := s.ClaimNegotiation(ctx, "agent", start, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.Ask(ctx, id, c.ClaimID, buyer.Question{Kind: buyer.AboutPrice, ExpiresAt: start.Add(time.Second),
		Step: buyer.Step{Send: []buyer.Send{{Kind: buyer.SendBid, AmountCents: 100}}, SeenSeq: c.EventSeq}}, start)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: a.ID, Account: admin, Answer: buyer.Yes, Via: buyer.Dashboard}, start); !errors.Is(err, ErrApprovalExpired) {
		t.Fatalf("an answer with a time from before the deadline: %v", err)
	}
	if _, err := s.UpdateRules(ctx, id, c.ClaimID, config.DefaultBuyRules(), start); !errors.Is(err, ErrClaimLost) {
		t.Fatalf("a claim whose lease ran out, with a time from before: %v", err)
	}
}

// What callers send is checked before it reaches Postgres.
func TestNegotiationInputChecks(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	in := newNegotiation(admin, watch, "m1")
	in.AskingCents = ptr(int64(-1))
	if _, _, err := s.StartNegotiation(ctx, in, now); !errors.Is(err, ErrNegotiationListing) {
		t.Errorf("negative asking price: %v", err)
	}
	in = newNegotiation(admin, watch, "m1")
	in.Rules.Mode = "sometimes"
	if _, _, err := s.StartNegotiation(ctx, in, now); err == nil {
		t.Error("invalid rules were stored")
	}
	for _, worker := range []string{"", "a\x00b", strings.Repeat("w", 101)} {
		if _, err := s.ClaimNegotiation(ctx, worker, now, testLease); !errors.Is(err, ErrWorker) {
			t.Errorf("worker %q: %v", worker, err)
		}
		if _, err := s.ClaimAction(ctx, worker, now, testLease); !errors.Is(err, ErrWorker) {
			t.Errorf("sender %q: %v", worker, err)
		}
	}
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	for _, bad := range []Incoming{
		{Kind: buyer.SendMessage, Text: "Hoi"},
		{Kind: buyer.SendMessage, Text: "  ", ExternalID: "x"},
		{Kind: buyer.SendBid, AmountCents: 0, ExternalID: "y"},
	} {
		if _, err := s.RecordIncoming(ctx, id, bad, now); !errors.Is(err, buyer.ErrInvalidStep) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	a := askPrice(t, s, id, now, 100)
	if _, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: a.ID, Account: "admin", Answer: buyer.Yes, Via: buyer.MCP}, now); !errors.Is(err, ErrApprovalNotFound) {
		t.Errorf("an account that isn't an ID: %v", err)
	}
	if err := s.PauseNegotiation(ctx, "admin", id, now); !errors.Is(err, ErrNegotiationNotFound) {
		t.Errorf("pause for an account that isn't an ID: %v", err)
	}
	if _, err := s.NegotiationDetail(ctx, "admin", id, now); !errors.Is(err, ErrNegotiationNotFound) {
		t.Errorf("detail for an account that isn't an ID: %v", err)
	}
}

// A seller who objected can't be negotiated with again, and a deleted account
// can't start one; a start racing the delete either fails or is stopped.
func TestStartChecksSellerAndAccount(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	if err := s.Queries.SkipSeller(ctx, db.SkipSellerParams{SellerID: 7, AddedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StartNegotiation(ctx, newNegotiation(admin, watch, "m1"), now); !errors.Is(err, ErrNegotiationSeller) {
		t.Fatalf("a skipped seller: %v", err)
	}
	for round := range 6 {
		account, err := s.CreateAccount(fmt.Sprintf("start%d@voorbeeld.nl", round), "long enough password", "nl")
		if err != nil {
			t.Fatal(err)
		}
		buyerAdmin(t, s, account)
		w := newWatch(t, s, manualTestConfig())
		execSQL(t, s, `UPDATE watches SET user_id = $2 WHERE id = $1`, w.WatchID, account)
		in := newNegotiation(account, w.WatchID, "m2")
		in.SellerID = ptr(int64(8))
		var startErr, deleteErr error
		begin := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			<-begin
			_, _, startErr = s.StartNegotiation(ctx, in, now)
		})
		wg.Go(func() {
			<-begin
			deleteErr = s.InTx(ctx, func(q *db.Queries) error {
				locked, err := q.LockAccount(ctx, account)
				if err != nil {
					return err
				}
				return s.deleteAccount(ctx, q, locked, true, "https://monitor.example/", now)
			})
		})
		close(begin)
		wg.Wait()
		if deleteErr != nil || startErr != nil && !errors.Is(startErr, ErrBuyerOff) && !errors.Is(startErr, ErrNegotiationProduct) {
			t.Fatalf("round %d: start %v, delete %v", round, startErr, deleteErr)
		}
		if n := countRows(t, s, `SELECT count(*) FROM negotiations WHERE user_id = $1 AND finished_at IS NULL`, account); n != 0 {
			t.Fatalf("round %d: an open negotiation on a deleted account (start %v)", round, startErr)
		}
	}
}

// A sender that loses the race for one account takes another account's action.
func TestClaimActionTriesAnotherAccount(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	second, err := s.CreateAccount("tweede@voorbeeld.nl", "long enough password", "nl")
	if err != nil {
		t.Fatal(err)
	}
	buyerAdmin(t, s, second)
	secondWatch := newWatch(t, s, manualTestConfig())
	execSQL(t, s, `UPDATE watches SET user_id = $2 WHERE id = $1`, secondWatch.WatchID, second)
	for round := range 5 {
		for i, item := range []string{"m1", "m2"} {
			id := startNegotiation(t, s, newNegotiation(admin, watch, fmt.Sprintf("%s%d", item, round)), now)
			queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: fmt.Sprint("eerste ", i)})
		}
		id := startNegotiation(t, s, newNegotiation(second, secondWatch.WatchID, fmt.Sprintf("m3%d", round)), now)
		queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "tweede"})
		results := make([]ClaimedAction, 2)
		errs := make([]error, 2)
		begin := make(chan struct{})
		var wg sync.WaitGroup
		for i := range 2 {
			wg.Go(func() {
				<-begin
				results[i], errs[i] = s.ClaimAction(ctx, fmt.Sprint("sender-", i), now, testLease)
			})
		}
		close(begin)
		wg.Wait()
		if errs[0] != nil || errs[1] != nil || results[0].Account == results[1].Account {
			t.Fatalf("round %d: %v; %+v", round, errs, results)
		}
		// Send everything, for the next round.
		for _, r := range results {
			if err := s.FinishAction(ctx, r.ID, r.ClaimID, ActionResult{Sent: true}, now); err != nil {
				t.Fatal(err)
			}
		}
		for {
			a, err := s.ClaimAction(ctx, "sender", now, testLease)
			if errors.Is(err, ErrNoAction) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := s.FinishAction(ctx, a.ID, a.ClaimID, ActionResult{Sent: true}, now); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// After money moved, 30 idle days give one "idle" event and no stop; 180 days
// stop it as idle_long. Before, 30 days stop it; a question counts as the
// state it was asked in.
func TestIdleAfterMoneyMoved(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	paid := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	execSQL(t, s, `UPDATE negotiations SET state = 'paid', agreed_cents = 25000 WHERE id = $1`, paid)
	asking := startNegotiation(t, s, newNegotiation(admin, watch, "m2"), now)
	execSQL(t, s, `UPDATE negotiations SET state = 'pickup_planned', agreed_cents = 25000 WHERE id = $1`, asking)
	askPrice(t, s, asking, now, 100)
	early := startNegotiation(t, s, newNegotiation(admin, watch, "m3"), now)
	askPrice(t, s, early, now, 100)
	month := now.Add(-NegotiationIdle - time.Hour)
	execSQL(t, s, `UPDATE negotiations SET last_event_at = $1`, month)

	pruned, err := s.PruneNegotiations(ctx, now)
	if err != nil || pruned.Noticed != 2 || pruned.Stopped != 1 {
		t.Fatalf("after a month: %+v %v", pruned, err)
	}
	if negotiationState(t, s, paid) != "paid" || negotiationState(t, s, asking) != "waiting_for_you" || negotiationState(t, s, early) != "stopped" {
		t.Fatalf("states: %s %s %s", negotiationState(t, s, paid), negotiationState(t, s, asking), negotiationState(t, s, early))
	}
	if n := countRows(t, s, `SELECT count(*) FROM negotiation_events WHERE negotiation_id = $1 AND kind = 'idle' AND reason = 'idle'`, paid); n != 1 {
		t.Fatalf("%d idle events", n)
	}
	// One notice, not one a night; the notice doesn't count as activity.
	if again, err := s.PruneNegotiations(ctx, now.Add(24*time.Hour)); err != nil || again.Noticed != 0 || again.Stopped != 0 {
		t.Fatalf("the next night: %+v %v", again, err)
	}
	if countRows(t, s, `SELECT count(*) FROM negotiations WHERE id = $1 AND last_event_at = $2`, paid, month) != 1 {
		t.Fatal("the idle event reset the idle time")
	}
	execSQL(t, s, `UPDATE negotiations SET last_event_at = $1 WHERE finished_at IS NULL`, now.Add(-NegotiationIdleLong-time.Hour))
	if pruned, err := s.PruneNegotiations(ctx, now); err != nil || pruned.Stopped != 2 {
		t.Fatalf("after half a year: %+v %v", pruned, err)
	}
	var reason string
	if err := s.DB.QueryRow(ctx, `SELECT e.reason FROM negotiations n JOIN negotiation_events e ON e.negotiation_id = n.id AND e.seq = n.event_seq WHERE n.id = $1 AND n.state = 'stopped'`, paid).Scan(&reason); err != nil || reason != ReasonIdleLong {
		t.Fatalf("stopped with %q %v", reason, err)
	}
	// The two lists and the two periods, as docs/BUYER.md names them.
	if NegotiationIdleLong != 180*24*time.Hour ||
		!slices.Equal(IdleStopStates, []buyer.State{buyer.Found, buyer.Contacted, buyer.Negotiating, buyer.Agreed}) ||
		!slices.Equal(IdleNoticeStates, []buyer.State{buyer.PickupPlanned, buyer.Ordered, buyer.Paid}) {
		t.Fatal("an idle rule changed: change docs/BUYER.md with it")
	}
}

// An opening bid is first contact too.
func TestOpeningBidIsContact(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendBid, AmountCents: 20000})
	sendNext(t, s, now, ActionResult{Sent: true})
	if state := negotiationState(t, s, id); state != "contacted" {
		t.Fatalf("after the opening bid: %s", state)
	}
}

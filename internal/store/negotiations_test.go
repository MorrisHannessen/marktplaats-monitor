package store

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/testkit"
)

const testLease = 5 * time.Minute

// buyerStore is a store with the test admin and one product of theirs.
func buyerStore(t *testing.T) (s *Store, admin, watch string, now time.Time) {
	t.Helper()
	s = testStore(t)
	w := newWatch(t, s, manualTestConfig())
	return w, testkit.Admin(t, s.DB), w.WatchID, time.Now().UTC().Truncate(time.Microsecond)
}

func newNegotiation(admin, watch, item string) NewNegotiation {
	return NewNegotiation{Account: admin, WatchID: watch, ItemID: item, Title: "PS5 disc", URL: "https://www.marktplaats.nl/v/" + item,
		AskingCents: ptr(int64(30000)), PriceType: "FIXED", SellerID: ptr(int64(7)), Rules: askRules()}
}

// askRules are the default rules in "ask me everything": on, so a negotiation
// can start.
func askRules() config.BuyRules {
	r := config.DefaultBuyRules()
	r.Mode = config.BuyModeAsk
	return r
}

func startNegotiation(t *testing.T, s *Store, in NewNegotiation, now time.Time) string {
	t.Helper()
	id, created, err := s.StartNegotiation(t.Context(), in, now)
	if err != nil || !created {
		t.Fatalf("StartNegotiation: %q %v %v", id, created, err)
	}
	return id
}

func mustClaim(t *testing.T, s *Store, worker string, now time.Time) ClaimedNegotiation {
	t.Helper()
	c, err := s.ClaimNegotiation(t.Context(), worker, now, testLease)
	if err != nil {
		t.Fatalf("ClaimNegotiation: %v", err)
	}
	return c
}

func negotiationState(t *testing.T, s *Store, id string) string {
	t.Helper()
	var state string
	if err := s.DB.QueryRow(t.Context(), `SELECT state FROM negotiations WHERE id = $1`, id).Scan(&state); err != nil {
		t.Fatal(err)
	}
	return state
}

func eventKinds(t *testing.T, s *Store, id string) []string {
	t.Helper()
	events, err := s.Queries.NegotiationEvents(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	kinds := []string{}
	for i, e := range events {
		if e.Seq != int64(i+1) {
			t.Fatalf("event %d has seq %d: not in order", i, e.Seq)
		}
		kinds = append(kinds, e.Kind)
	}
	return kinds
}

// dueOnly makes negotiation id the only one due, so the next claim takes it.
func dueOnly(t *testing.T, s *Store, id string, now time.Time) {
	t.Helper()
	execSQL(t, s, `UPDATE negotiations SET wake_at = CASE WHEN id = $1 THEN $2::timestamptz END WHERE finished_at IS NULL`, id, now)
}

// askPrice claims negotiation id and asks to bid amount, as an agent outside
// its limits does, and lets the claim go.
func askPrice(t *testing.T, s *Store, id string, now time.Time, amount int64) Approval {
	t.Helper()
	dueOnly(t, s, id, now)
	c := mustClaim(t, s, "agent", now)
	if c.ID != id {
		t.Fatalf("claimed %s, want %s", c.ID, id)
	}
	a, err := s.Ask(t.Context(), c.ID, c.ClaimID, buyer.Question{Kind: buyer.AboutPrice, Note: "Verkoper vraagt €280",
		Step: buyer.Step{Send: []buyer.Send{{Kind: buyer.SendBid, AmountCents: amount}}, SeenSeq: c.EventSeq}, ExpiresAt: now.Add(time.Hour)}, now)
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if err := s.ReleaseNegotiation(t.Context(), c.ID, c.ClaimID, nil, now); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestStartNegotiation(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	// One open negotiation per account and listing: starting again returns it.
	again, created, err := s.StartNegotiation(ctx, newNegotiation(admin, watch, "m1"), now)
	if err != nil || created || again != id {
		t.Fatalf("second start: %q %v %v", again, created, err)
	}
	if got := eventKinds(t, s, id); !slices.Equal(got, []string{"state", "rules"}) {
		t.Fatalf("events %v", got)
	}
	var rules []byte
	if err := s.DB.QueryRow(ctx, `SELECT data FROM negotiation_events WHERE negotiation_id = $1 AND kind = 'rules'`, id).Scan(&rules); err != nil {
		t.Fatal(err)
	}
	if r, err := config.ReadBuyRules(rules); err != nil || r != askRules() {
		t.Fatalf("the rules' copy reads %+v, %v", r, err)
	}
	// Someone else's product, an archived one, a bad listing.
	other, err := s.CreateAccount("ander@voorbeeld.nl", "long enough password", "nl")
	if err != nil {
		t.Fatal(err)
	}
	// A normal account can't use the buyer (until #83).
	if _, _, err := s.StartNegotiation(ctx, newNegotiation(other, watch, "m2"), now); !errors.Is(err, ErrBuyerOff) {
		t.Errorf("a normal account: %v", err)
	}
	buyerAdmin(t, s, other)
	if _, _, err := s.StartNegotiation(ctx, newNegotiation(other, watch, "m2"), now); !errors.Is(err, ErrNegotiationProduct) {
		t.Errorf("someone else's product: %v", err)
	}
	off := newNegotiation(admin, watch, "m2")
	off.Rules = config.DefaultBuyRules()
	if _, _, err := s.StartNegotiation(ctx, off, now); !errors.Is(err, ErrBuyerRulesOff) {
		t.Errorf("rules that are off: %v", err)
	}
	if _, _, err := s.StartNegotiation(ctx, newNegotiation(admin, watch, "x1"), now); !errors.Is(err, ErrNegotiationListing) {
		t.Errorf("bad listing: %v", err)
	}
	if _, _, err := s.StartNegotiation(ctx, newNegotiation(admin, "not-a-uuid", "m2"), now); !errors.Is(err, ErrNegotiationProduct) {
		t.Errorf("bad product ID: %v", err)
	}
	// After it ends, a new one can start on the same listing.
	if err := s.CancelNegotiation(ctx, admin, id, now); err != nil {
		t.Fatal(err)
	}
	if next := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now); next == id {
		t.Fatal("the cancelled negotiation came back")
	}
	execSQL(t, s, `UPDATE watches SET archived_at = now() WHERE id = $1`, watch)
	if _, _, err := s.StartNegotiation(ctx, newNegotiation(admin, watch, "m3"), now); !errors.Is(err, ErrNegotiationProduct) {
		t.Errorf("archived product: %v", err)
	}
}

// Two workers never claim the same negotiation.
func TestClaimNegotiationOnce(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	var wg sync.WaitGroup
	var mu sync.Mutex
	claimed, none := 0, 0
	for i := range 8 {
		wg.Go(func() {
			_, err := s.ClaimNegotiation(t.Context(), fmt.Sprintf("worker-%d", i), now, testLease)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				claimed++
			case errors.Is(err, ErrNoNegotiation):
				none++
			default:
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if claimed != 1 || none != 7 {
		t.Fatalf("claimed %d, none %d; want 1 and 7", claimed, none)
	}
}

func TestClaimNegotiationsConcurrently(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	s.BuyerLimits.Open = 100
	for i := range 20 {
		startNegotiation(t, s, newNegotiation(admin, watch, fmt.Sprintf("m%d", i+1)), now)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	seen := map[string]int{}
	for w := range 8 {
		wg.Go(func() {
			for {
				c, err := s.ClaimNegotiation(t.Context(), fmt.Sprintf("worker-%d", w), now, testLease)
				if errors.Is(err, ErrNoNegotiation) {
					return
				}
				if err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				seen[c.ID]++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if len(seen) != 20 {
		t.Fatalf("claimed %d negotiations, want 20", len(seen))
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("%s claimed %d times", id, n)
		}
	}
}

// A claim whose lease ran out can be taken over; the old claim can then do
// nothing.
func TestClaimLease(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	first := mustClaim(t, s, "a", now)
	if first.ID != id || first.State != buyer.Found || first.EventSeq != 2 || first.Rules != askRules() || first.Account != admin {
		t.Fatalf("claimed %+v", first)
	}
	// Claiming cleared its wake-up, and a seller's message wakes it again,
	// but it stays with the first worker while the lease runs.
	if _, err := s.RecordIncoming(ctx, id, Incoming{Kind: buyer.SendMessage, Text: "Ja hoor", ExternalID: "x1"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimNegotiation(ctx, "b", now, testLease); !errors.Is(err, ErrNoNegotiation) {
		t.Fatalf("claimed while leased: %v", err)
	}
	later := now.Add(testLease + time.Second)
	second := mustClaim(t, s, "b", later)
	if second.ClaimID == first.ClaimID {
		t.Fatal("the same claim token twice")
	}
	step := buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Hoi"}}, SeenSeq: second.EventSeq}
	if err := s.ApplyStep(ctx, id, first.ClaimID, step, nil, later); !errors.Is(err, ErrClaimLost) {
		t.Errorf("ApplyStep with the old claim: %v", err)
	}
	if err := s.ReleaseNegotiation(ctx, id, first.ClaimID, nil, later); !errors.Is(err, ErrClaimLost) {
		t.Errorf("Release with the old claim: %v", err)
	}
	if err := s.ApplyStep(ctx, id, second.ClaimID, step, nil, later); err != nil {
		t.Fatal(err)
	}
	if err := s.ReleaseNegotiation(ctx, id, second.ClaimID, nil, later); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimNegotiation(ctx, "c", later, testLease); !errors.Is(err, ErrNoNegotiation) {
		t.Errorf("nothing woke it, yet it was claimed: %v", err)
	}
}

// One step per claim: a retry, for example after a commit that seemed to
// fail, queues nothing twice.
func TestApplyStepOncePerClaim(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	c := mustClaim(t, s, "agent", now)
	step := buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Hoi, is hij er nog?"}, {Kind: buyer.SendBid, AmountCents: 24000}}, Reason: "opening", SeenSeq: c.EventSeq}
	if err := s.ApplyStep(ctx, id, c.ClaimID, step, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyStep(ctx, id, c.ClaimID, step, nil, now); !errors.Is(err, ErrStepDone) {
		t.Fatalf("retry: %v", err)
	}
	if _, err := s.Ask(ctx, id, c.ClaimID, buyer.Question{Kind: buyer.AboutConfirm, ExpiresAt: now.Add(time.Hour), Step: buyer.Step{SeenSeq: c.EventSeq}}, now); !errors.Is(err, ErrStepDone) {
		t.Fatalf("a question after the step: %v", err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE negotiation_id = $1 AND status = 'pending'`, id); n != 2 {
		t.Fatalf("%d actions, want 2", n)
	}
	// Queued is not sent: it is still found.
	if state := negotiationState(t, s, id); state != "found" {
		t.Fatalf("state %s", state)
	}
}

// A step decided before the seller wrote again is refused; a message during
// the claim wakes the negotiation after it.
func TestStepOnAnOldThread(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	c := mustClaim(t, s, "agent", now)
	if _, err := s.RecordIncoming(ctx, id, Incoming{Kind: buyer.SendMessage, Text: "Verkocht, sorry", ExternalID: "t-1"}, now); err != nil {
		t.Fatal(err)
	}
	err := s.ApplyStep(ctx, id, c.ClaimID, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendBid, AmountCents: 25000}}, SeenSeq: c.EventSeq}, nil, now)
	if !errors.Is(err, ErrThreadChanged) {
		t.Fatalf("step on an old thread: %v", err)
	}
	if err := s.ApplyStep(ctx, id, c.ClaimID, buyer.Step{SeenSeq: c.EventSeq + 10}, nil, now); !errors.Is(err, buyer.ErrInvalidStep) {
		t.Fatalf("seen_seq after the last event: %v", err)
	}
	tomorrow := now.Add(24 * time.Hour)
	if err := s.ReleaseNegotiation(ctx, id, c.ClaimID, &tomorrow, now); err != nil {
		t.Fatal(err)
	}
	again := mustClaim(t, s, "agent", now)
	// The message, and found → contacted → negotiating.
	if again.EventSeq != c.EventSeq+3 {
		t.Fatalf("event_seq %d, want %d", again.EventSeq, c.EventSeq+3)
	}
	if err := s.ApplyStep(ctx, id, again.ClaimID, buyer.Step{To: buyer.Lost, Reason: "sold", SeenSeq: again.EventSeq}, nil, now); err != nil {
		t.Fatal(err)
	}
	if state := negotiationState(t, s, id); state != "lost" {
		t.Fatalf("state %s", state)
	}
	if err := s.ReleaseNegotiation(ctx, id, again.ClaimID, &tomorrow, now); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM negotiations WHERE id = $1 AND wake_at IS NULL AND finished_at IS NOT NULL`, id); n != 1 {
		t.Fatal("a finished negotiation has a wake-up")
	}
}

// One approval answered twice counts once: a yes from Telegram and a no from
// the dashboard at the same moment.
func TestApprovalAnsweredTwice(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	yesWon := 0
	for round := range 6 {
		onSale(t, s, watch, admin, fmt.Sprintf("m%d", round+1), now)
		id := startNegotiation(t, s, newNegotiation(admin, watch, fmt.Sprintf("m%d", round+1)), now)
		a := askPrice(t, s, id, now, 27000)
		if a.NegotiationID != id || a.Status != "open" || negotiationState(t, s, id) != "waiting_for_you" {
			t.Fatalf("asked %+v, state %s", a, negotiationState(t, s, id))
		}
		answers := []AnswerInput{
			{ApprovalID: a.ID, Account: admin, Answer: buyer.Yes, Via: buyer.Telegram, From: "chat-1"},
			{ApprovalID: a.ID, Account: admin, Answer: buyer.No, Via: buyer.Dashboard},
		}
		// Which one starts first takes turns, so both get to win.
		if round%2 == 1 {
			answers[0], answers[1] = answers[1], answers[0]
		}
		results := make([]AnswerResult, 2)
		errs := make([]error, 2)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range answers {
			wg.Go(func() {
				<-start
				results[i], errs[i] = s.AnswerApproval(ctx, answers[i], now)
			})
		}
		close(start)
		wg.Wait()
		winner := slices.IndexFunc(errs, func(err error) bool { return err == nil })
		if winner < 0 || !errors.Is(errs[1-winner], ErrApprovalAnswered) {
			t.Fatalf("round %d: errors %v", round, errs)
		}
		// The loser gets the winner's answer.
		if got := results[1-winner].Approval; got.Status != "answered" || got.Answer != string(answers[winner].Answer) || got.AnsweredVia != string(answers[winner].Via) {
			t.Fatalf("round %d: the second answer got %+v", round, got)
		}
		if n := countRows(t, s, `SELECT count(*) FROM negotiation_events WHERE negotiation_id = $1 AND kind = 'answer'`, id); n != 1 {
			t.Fatalf("round %d: %d answer events", round, n)
		}
		actions := countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE negotiation_id = $1`, id)
		if answers[winner].Answer == buyer.Yes {
			yesWon++
			if actions != 1 || countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE negotiation_id = $1 AND kind = 'bid' AND amount_cents = 27000 AND send_key = $2`, id, "approval:"+a.ID+":0") != 1 {
				t.Fatalf("round %d: a yes queued %d actions, want exactly the bid", round, actions)
			}
		} else if actions != 0 {
			t.Fatalf("round %d: a no queued %d actions", round, actions)
		}
		if state := negotiationState(t, s, id); state != "found" {
			t.Fatalf("round %d: back in %s, want found", round, state)
		}
		// A third answer, later, gets the first one too.
		if r, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: a.ID, Account: admin, Answer: buyer.Stop, Via: buyer.MCP}, now); !errors.Is(err, ErrApprovalAnswered) || r.Approval.Answer != string(answers[winner].Answer) {
			t.Fatalf("round %d: third answer %v %+v", round, err, r)
		}
	}
	t.Logf("yes won %d of 6 rounds", yesWon)
}

// An expired approval can't be answered, also before anything closed it.
func TestApprovalExpired(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	a := askPrice(t, s, id, now, 27000)
	late := now.Add(time.Hour)
	r, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: a.ID, Account: admin, Answer: buyer.Yes, Via: buyer.Dashboard}, late)
	if !errors.Is(err, ErrApprovalExpired) || r.Approval.Status != "expired" {
		t.Fatalf("answer at expiry: %v %+v", err, r)
	}
	if n := countRows(t, s, `SELECT count(*) FROM approvals WHERE id = $1 AND status = 'open'`, a.ID); n != 1 {
		t.Fatal("the refused answer changed the question")
	}
	if n := countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE negotiation_id = $1`, id); n != 0 {
		t.Fatal("an expired yes queued something")
	}
	// The negotiation wakes at expiry; the claim closes the question.
	if _, err := s.ClaimNegotiation(ctx, "agent", late.Add(-time.Second), testLease); !errors.Is(err, ErrNoNegotiation) {
		t.Fatalf("claimed while the question runs: %v", err)
	}
	c := mustClaim(t, s, "agent", late)
	if c.ID != id || c.State != buyer.Found {
		t.Fatalf("claimed %+v", c)
	}
	if n := countRows(t, s, `SELECT count(*) FROM approvals WHERE id = $1 AND status = 'expired'`, a.ID); n != 1 {
		t.Fatal("the claim didn't close the question")
	}
	if _, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: a.ID, Account: admin, Answer: buyer.No, Via: buyer.Dashboard}, now); !errors.Is(err, ErrApprovalExpired) {
		t.Fatalf("answer after it closed: %v", err)
	}
	kinds := eventKinds(t, s, id)
	if !slices.Equal(kinds[len(kinds)-2:], []string{"question_closed", "state"}) {
		t.Fatalf("events %v", kinds)
	}
}

// A seller's message closes the open question: a yes never answers a
// question the seller has changed. The agent asks again, and an answer to the
// old one points at the new one.
func TestApprovalSuperseded(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	old := askPrice(t, s, id, now, 27000)
	if _, err := s.RecordIncoming(ctx, id, Incoming{Kind: buyer.SendBid, AmountCents: 26000, ExternalID: "bid-1"}, now); err != nil {
		t.Fatal(err)
	}
	if state := negotiationState(t, s, id); state != "negotiating" {
		t.Fatalf("state %s after the seller's bid", state)
	}
	r, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: old.ID, Account: admin, Answer: buyer.Yes, Via: buyer.MCP}, now)
	if !errors.Is(err, ErrApprovalSuperseded) || r.Newer != nil || r.Approval.Status != "superseded" {
		t.Fatalf("answer to the old question: %v %+v", err, r)
	}
	newer := askPrice(t, s, id, now, 26000)
	r, err = s.AnswerApproval(ctx, AnswerInput{ApprovalID: old.ID, Account: admin, Answer: buyer.Yes, Via: buyer.MCP}, now)
	if !errors.Is(err, ErrApprovalSuperseded) || r.Newer == nil || r.Newer.ID != newer.ID {
		t.Fatalf("answer to the old question: %v %+v", err, r)
	}
	if n := countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE negotiation_id = $1`, id); n != 0 {
		t.Fatal("a superseded yes queued something")
	}
}

// A seller's message and a yes at the same moment: one of them wins, never a
// yes on a question the message closed.
func TestSellerMessageRacesAYes(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	for round := range 6 {
		// A yes that wins is re-checked against the listing and the rules.
		onSale(t, s, watch, admin, fmt.Sprintf("m%d", round+1), now)
		id := startNegotiation(t, s, newNegotiation(admin, watch, fmt.Sprintf("m%d", round+1)), now)
		a := askPrice(t, s, id, now, 27000)
		var answerErr, messageErr error
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			<-start
			_, answerErr = s.AnswerApproval(ctx, AnswerInput{ApprovalID: a.ID, Account: admin, Answer: buyer.Yes, Via: buyer.Telegram}, now)
		})
		wg.Go(func() {
			<-start
			_, messageErr = s.RecordIncoming(ctx, id, Incoming{Kind: buyer.SendMessage, Text: "Voor 280 mag je hem hebben", ExternalID: "t-2"}, now)
		})
		close(start)
		wg.Wait()
		if messageErr != nil {
			t.Fatal(messageErr)
		}
		var status string
		if err := s.DB.QueryRow(ctx, `SELECT status FROM approvals WHERE id = $1`, a.ID).Scan(&status); err != nil {
			t.Fatal(err)
		}
		actions := countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE negotiation_id = $1`, id)
		switch {
		case answerErr == nil && status == "answered" && actions == 1:
		case errors.Is(answerErr, ErrApprovalSuperseded) && status == "superseded" && actions == 0:
		default:
			t.Fatalf("round %d: answer %v, status %s, %d actions", round, answerErr, status, actions)
		}
	}
}

// A yes while the claim that asked still holds the negotiation: the yes
// applies, and the claim, whose one step was the question, adds nothing.
func TestYesDuringTheAskingClaim(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	onSale(t, s, watch, admin, "m1", now)
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	c := mustClaim(t, s, "agent", now)
	a, err := s.Ask(ctx, id, c.ClaimID, buyer.Question{Kind: buyer.AboutConfirm, ExpiresAt: now.Add(time.Hour),
		Step: buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Hoi!"}}, SeenSeq: c.EventSeq}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: a.ID, Account: admin, Answer: buyer.Yes, Via: buyer.Dashboard}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyStep(ctx, id, c.ClaimID, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendBid, AmountCents: 1}}, SeenSeq: c.EventSeq}, nil, now); !errors.Is(err, ErrStepDone) {
		t.Fatalf("a second step from the asking claim: %v", err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE negotiation_id = $1 AND kind = 'message' AND body = 'Hoi!'`, id); n != 1 {
		t.Fatalf("%d messages queued, want 1", n)
	}
}

func TestAnswerKinds(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	other, err := s.CreateAccount("ander@voorbeeld.nl", "long enough password", "nl")
	if err != nil {
		t.Fatal(err)
	}

	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	a := askPrice(t, s, id, now, 27000)
	// A normal account can't answer at all; another admin's question is not found.
	if _, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: a.ID, Account: other, Answer: buyer.Yes, Via: buyer.Dashboard}, now); !errors.Is(err, ErrBuyerOff) {
		t.Fatalf("a normal account: %v", err)
	}
	buyerAdmin(t, s, other)
	if _, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: a.ID, Account: other, Answer: buyer.Yes, Via: buyer.Dashboard}, now); !errors.Is(err, ErrApprovalNotFound) {
		t.Fatalf("another account's question: %v", err)
	}
	// An admin who is blocked, or no longer an admin, can't answer their own.
	for _, change := range []string{`UPDATE users SET blocked_at = now() WHERE id = $1`, `UPDATE users SET role = 'user' WHERE id = $1`} {
		execSQL(t, s, change, admin)
		if _, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: a.ID, Account: admin, Answer: buyer.Yes, Via: buyer.Telegram}, now); !errors.Is(err, ErrBuyerOff) {
			t.Fatalf("%s: %v", change, err)
		}
		execSQL(t, s, `UPDATE users SET blocked_at = NULL, role = 'admin' WHERE id = $1`, admin)
	}
	for _, bad := range []AnswerInput{
		{ApprovalID: "nope", Account: admin, Answer: buyer.Yes, Via: buyer.Dashboard},
		{ApprovalID: "0192f3a4-0000-7000-8000-000000000001", Account: admin, Answer: buyer.Yes, Via: buyer.Dashboard},
	} {
		if _, err := s.AnswerApproval(ctx, bad, now); !errors.Is(err, ErrApprovalNotFound) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	for _, bad := range []AnswerInput{
		{ApprovalID: a.ID, Account: admin, Answer: "ja", Via: buyer.Dashboard},
		{ApprovalID: a.ID, Account: admin, Answer: buyer.Yes, Text: "ok", Via: buyer.Dashboard},
		{ApprovalID: a.ID, Account: admin, Answer: buyer.Write, Via: buyer.Dashboard},
		{ApprovalID: a.ID, Account: admin, Answer: buyer.Yes, Via: "email"},
	} {
		if _, err := s.AnswerApproval(ctx, bad, now); !errors.Is(err, ErrAnswerInvalid) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	// Write: the user's own words go out as their message.
	r, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: a.ID, Account: admin, Answer: buyer.Write, Text: "Ik bied 265, laatste bod", Via: buyer.Telegram, From: "42"}, now)
	if err != nil || r.Approval.AnswerText != "Ik bied 265, laatste bod" {
		t.Fatal(err, r)
	}
	if n := countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE negotiation_id = $1 AND made_by = 'user' AND body = 'Ik bied 265, laatste bod'`, id); n != 1 {
		t.Fatal("the user's message wasn't queued")
	}
	var by, via, from string
	if err := s.DB.QueryRow(ctx, `SELECT answered_by::text, answered_via, answered_from FROM approvals WHERE id = $1`, a.ID).Scan(&by, &via, &from); err != nil || by != admin || via != "telegram" || from != "42" {
		t.Fatalf("who answered where: %q %q %q %v", by, via, from, err)
	}

	// Instruct: words for the agent, nothing sent, the agent woken.
	id2 := startNegotiation(t, s, newNegotiation(admin, watch, "m2"), now)
	b := askPrice(t, s, id2, now, 27000)
	if _, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: b.ID, Account: admin, Answer: buyer.Instruct, Text: "bied 265, niet meer", Via: buyer.Dashboard}, now); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE negotiation_id = $1`, id2); n != 0 {
		t.Fatal("an instruction was sent")
	}
	if c := mustClaim(t, s, "agent", now); c.ID != id2 && c.ID != id {
		t.Fatalf("claimed %s", c.ID)
	}

	// Stop: the negotiation ends.
	id3 := startNegotiation(t, s, newNegotiation(admin, watch, "m3"), now)
	c := askPrice(t, s, id3, now, 27000)
	if _, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: c.ID, Account: admin, Answer: buyer.Stop, Via: buyer.Telegram}, now); err != nil {
		t.Fatal(err)
	}
	if state := negotiationState(t, s, id3); state != "cancelled" {
		t.Fatalf("after stop: %s", state)
	}
}

// Moves the diagram doesn't allow change nothing; a final state cancels what
// wasn't sent and closes the question.
func TestNegotiationTransitions(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	c := mustClaim(t, s, "agent", now)
	err := s.ApplyStep(ctx, id, c.ClaimID, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Deal"}}, To: buyer.Agreed, AgreedCents: 25000, SeenSeq: c.EventSeq}, nil, now)
	if !errors.Is(err, ErrNegotiationNotAllowed) {
		t.Fatalf("found → agreed: %v", err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE negotiation_id = $1`, id); n != 0 || negotiationState(t, s, id) != "found" {
		t.Fatal("a refused step changed something")
	}
	// The step may still be taken: the refusal rolled back.
	if err := s.ApplyStep(ctx, id, c.ClaimID, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Hoi"}}, SeenSeq: c.EventSeq}, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ReleaseNegotiation(ctx, id, c.ClaimID, nil, now); err != nil {
		t.Fatal(err)
	}
	// Sent: found → contacted. The seller answers: → negotiating.
	sent := sendNext(t, s, now, ActionResult{Sent: true, ExternalID: "msg-1"})
	if sent.NegotiationID != id || negotiationState(t, s, id) != "contacted" {
		t.Fatalf("after sending: %s", negotiationState(t, s, id))
	}
	if _, err := s.RecordIncoming(ctx, id, Incoming{Kind: buyer.SendMessage, Text: "Hallo", ExternalID: "t-3"}, now); err != nil {
		t.Fatal(err)
	}
	if state := negotiationState(t, s, id); state != "negotiating" {
		t.Fatalf("after the seller's answer: %s", state)
	}
	c = mustClaim(t, s, "agent", now)
	if err := s.ApplyStep(ctx, id, c.ClaimID, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Deal voor 250"}}, To: buyer.Agreed, AgreedCents: 25000, SeenSeq: c.EventSeq}, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ReleaseNegotiation(ctx, id, c.ClaimID, nil, now); err != nil {
		t.Fatal(err)
	}
	a := askPrice(t, s, id, now, 100)
	if err := s.CancelNegotiation(ctx, admin, id, now); err != nil {
		t.Fatal(err)
	}
	var state string
	var agreed int64
	var finished *time.Time
	if err := s.DB.QueryRow(ctx, `SELECT state, agreed_cents, finished_at FROM negotiations WHERE id = $1`, id).Scan(&state, &agreed, &finished); err != nil {
		t.Fatal(err)
	}
	if state != "cancelled" || agreed != 25000 || finished == nil {
		t.Fatalf("cancelled: %s %d %v", state, agreed, finished)
	}
	if n := countRows(t, s, `SELECT count(*) FROM approvals WHERE id = $1 AND status = 'cancelled'`, a.ID); n != 1 {
		t.Fatal("the question stayed open")
	}
	if n := countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE negotiation_id = $1 AND status = 'pending'`, id); n != 0 {
		t.Fatal("unsent actions stayed")
	}
	if err := s.CancelNegotiation(ctx, admin, id, now); !errors.Is(err, ErrNegotiationNotAllowed) {
		t.Fatalf("cancel a cancelled one: %v", err)
	}
	if _, err := s.ClaimAction(ctx, "sender", now, testLease); !errors.Is(err, ErrNoAction) {
		t.Fatalf("an action of a cancelled negotiation: %v", err)
	}
}

// sendNext claims the next action and finishes it with result.
func sendNext(t *testing.T, s *Store, now time.Time, result ActionResult) ClaimedAction {
	t.Helper()
	a, err := s.ClaimAction(t.Context(), "sender", now, testLease)
	if err != nil {
		t.Fatalf("ClaimAction: %v", err)
	}
	if err := s.FinishAction(t.Context(), a.ID, a.ClaimID, result, now); err != nil {
		t.Fatalf("FinishAction: %v", err)
	}
	return a
}

// queueStep claims negotiation id, applies a step that sends sends, and lets
// it go.
func queueStep(t *testing.T, s *Store, id string, now time.Time, sends ...buyer.Send) ClaimedNegotiation {
	t.Helper()
	dueOnly(t, s, id, now)
	c := mustClaim(t, s, "agent", now)
	if err := s.ApplyStep(t.Context(), c.ID, c.ClaimID, buyer.Step{Send: sends, SeenSeq: c.EventSeq}, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ReleaseNegotiation(t.Context(), c.ID, c.ClaimID, nil, now); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPauseAndTakeOver(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "Hoi"})
	// Pause racing a send: the one being sent finishes.
	sending, err := s.ClaimAction(ctx, "sender", now, testLease)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PauseNegotiation(ctx, admin, id, now); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishAction(ctx, sending.ID, sending.ClaimID, ActionResult{Sent: true}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ResumeNegotiation(ctx, admin, id, now); err != nil {
		t.Fatal(err)
	}

	// A question and an unsent action: pausing closes the one and cancels
	// the other.
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendBid, AmountCents: 20000})
	a := askPrice(t, s, id, now, 27000)
	if err := s.PauseNegotiation(ctx, admin, id, now); err != nil {
		t.Fatal(err)
	}
	if err := s.PauseNegotiation(ctx, admin, id, now); err != nil {
		t.Fatalf("pausing twice: %v", err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM approvals WHERE id = $1 AND status = 'cancelled'`, a.ID); n != 1 {
		t.Fatal("the question stayed open")
	}
	if _, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: a.ID, Account: admin, Answer: buyer.Yes, Via: buyer.Dashboard}, now); !errors.Is(err, ErrApprovalCancelled) {
		t.Fatalf("answering a question the pause closed: %v", err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE negotiation_id = $1 AND status = 'pending'`, id); n != 0 {
		t.Fatal("an unsent action stayed")
	}
	if negotiationState(t, s, id) != "contacted" {
		t.Fatalf("state %s", negotiationState(t, s, id))
	}
	if _, err := s.ClaimNegotiation(ctx, "agent", now, testLease); !errors.Is(err, ErrNoNegotiation) {
		t.Fatalf("a paused negotiation was claimed: %v", err)
	}
	if err := s.ResumeNegotiation(ctx, admin, id, now); err != nil {
		t.Fatal(err)
	}

	// Take over: the user's own message goes out, the AI's doesn't.
	c := mustClaim(t, s, "agent", now)
	if err := s.ApplyStep(ctx, id, c.ClaimID, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendBid, AmountCents: 21000}}, SeenSeq: c.EventSeq}, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := s.TakeOverNegotiation(ctx, admin, id, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ReleaseNegotiation(ctx, id, c.ClaimID, nil, now); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE negotiation_id = $1 AND status = 'pending'`, id); n != 0 {
		t.Fatal("the AI's action survived the take-over")
	}
	n, err := s.Queries.LockNegotiation(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := queueAction(ctx, s.Queries, &n, "user:1", "0192f3a4-0000-7000-8000-000000000009", 0, buyer.SendMessage, "Zelf geschreven", nil, byUser, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimNegotiation(ctx, "agent", now, testLease); !errors.Is(err, ErrNoNegotiation) {
		t.Fatalf("the agent claimed a negotiation the user drives: %v", err)
	}
	if a := sendNext(t, s, now, ActionResult{Sent: true}); a.MadeBy != "user" || a.Text != "Zelf geschreven" {
		t.Fatalf("sent %+v", a)
	}
	if err := s.HandBackNegotiation(ctx, admin, id, now); err != nil {
		t.Fatal(err)
	}
	if c := mustClaim(t, s, "agent", now); c.ID != id {
		t.Fatal("hand back didn't wake the agent")
	}
	kinds := eventKinds(t, s, id)
	for _, want := range []string{"paused", "resumed", "taken_over", "handed_back", "message_out"} {
		if !slices.Contains(kinds, want) {
			t.Errorf("no %s event in %v", want, kinds)
		}
	}
	other, err := s.CreateAccount("ander@voorbeeld.nl", "long enough password", "nl")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PauseNegotiation(ctx, other, id, now); !errors.Is(err, ErrNegotiationNotFound) {
		t.Fatalf("someone else pauses it: %v", err)
	}
}

// The sender takes one action of an account at a time, in order.
func TestClaimActionOnePerAccount(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id1 := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	id2 := startNegotiation(t, s, newNegotiation(admin, watch, "m2"), now)
	queueStep(t, s, id1, now, buyer.Send{Kind: buyer.SendMessage, Text: "Hoi een"}, buyer.Send{Kind: buyer.SendBid, AmountCents: 100})
	queueStep(t, s, id2, now, buyer.Send{Kind: buyer.SendMessage, Text: "Hoi twee"})

	var wg sync.WaitGroup
	results := make([]ClaimedAction, 4)
	errs := make([]error, 4)
	start := make(chan struct{})
	for i := range 4 {
		wg.Go(func() {
			<-start
			results[i], errs[i] = s.ClaimAction(ctx, fmt.Sprintf("sender-%d", i), now, testLease)
		})
	}
	close(start)
	wg.Wait()
	got := -1
	for i, err := range errs {
		switch {
		case err == nil && got < 0:
			got = i
		case err == nil:
			t.Fatalf("two actions of one account claimed at once: %+v and %+v", results[got], results[i])
		case !errors.Is(err, ErrNoAction):
			t.Fatal(err)
		}
	}
	if got < 0 || results[got].Kind != buyer.SendMessage || results[got].Unsure {
		t.Fatalf("claimed %v %v", results, errs)
	}
	first := results[got]
	// A stale claim can't finish it; the lease running out makes it unsure.
	if err := s.FinishAction(ctx, first.ID, "0192f3a4-0000-7000-8000-000000000001", ActionResult{Sent: true}, now); !errors.Is(err, ErrActionClaimLost) {
		t.Fatalf("stale claim: %v", err)
	}
	later := now.Add(testLease + time.Second)
	again, err := s.ClaimAction(ctx, "sender-9", later, testLease)
	if err != nil || again.ID != first.ID || !again.Unsure || again.Attempts != 2 {
		t.Fatalf("after the lease: %+v %v", again, err)
	}
	if err := s.FinishAction(ctx, first.ID, first.ClaimID, ActionResult{Sent: true}, later); !errors.Is(err, ErrActionClaimLost) {
		t.Fatalf("the first claim after another took it: %v", err)
	}
	if err := s.FinishAction(ctx, again.ID, again.ClaimID, ActionResult{Sent: true, ExternalID: "m-1"}, later); err != nil {
		t.Fatal(err)
	}
	// The rest goes out one by one: the bid only after its message.
	texts := []string{}
	for {
		a, err := s.ClaimAction(ctx, "sender", later, testLease)
		if errors.Is(err, ErrNoAction) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		texts = append(texts, fmt.Sprintf("%s %s %d", a.Kind, a.Text, a.AmountCents))
		if err := s.FinishAction(ctx, a.ID, a.ClaimID, ActionResult{Sent: true}, later); err != nil {
			t.Fatal(err)
		}
	}
	sent := append([]string{fmt.Sprintf("%s %s %d", first.Kind, first.Text, first.AmountCents)}, texts...)
	if len(sent) != 3 || slices.Index(sent, "bid  100") < slices.Index(sent, "message Hoi een 0") {
		t.Fatalf("sent %v: three, the bid after its message", sent)
	}
}

// A failed send cancels the rest of its step, refuses a step decided before
// it, and wakes the agent.
func TestFailedAction(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "Hoi"}, buyer.Send{Kind: buyer.SendBid, AmountCents: 100})
	dueOnly(t, s, id, now)
	before := mustClaim(t, s, "agent", now)
	sendNext(t, s, now, ActionResult{Error: "rate limited"})
	if err := s.ApplyStep(t.Context(), id, before.ClaimID, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendBid, AmountCents: 200}}, SeenSeq: before.EventSeq}, nil, now); !errors.Is(err, ErrThreadChanged) {
		t.Fatalf("a step decided before the failure: %v", err)
	}
	if err := s.ReleaseNegotiation(t.Context(), id, before.ClaimID, nil, now); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE negotiation_id = $1 AND status = 'cancelled' AND kind = 'bid'`, id); n != 1 {
		t.Fatal("the bid after a failed message is still queued")
	}
	if kinds := eventKinds(t, s, id); kinds[len(kinds)-1] != "action_failed" {
		t.Fatalf("events %v", kinds)
	}
	if c := mustClaim(t, s, "agent", now); c.ID != id || c.State != buyer.Found {
		t.Fatalf("claimed %+v", c)
	}
}

// A dry run decides and keeps what it would send, and sends nothing.
func TestDryRun(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	in := newNegotiation(admin, watch, "m1")
	in.DryRun = true
	id := startNegotiation(t, s, in, now)
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "Hoi"})
	if _, err := s.ClaimAction(ctx, "sender", now, testLease); !errors.Is(err, ErrNoAction) {
		t.Fatalf("a dry run sent: %v", err)
	}
	detail, err := s.NegotiationDetail(ctx, admin, id, now)
	if err != nil {
		t.Fatal(err)
	}
	if !detail.DryRun || detail.State != buyer.Contacted || len(detail.Actions) != 1 || detail.Actions[0].Status != "dry_run" || detail.Actions[0].Text != "Hoi" {
		t.Fatalf("dry run: %+v", detail)
	}
}

// Blocked, deleted and normal accounts are never claimed; deleting an account
// stops its negotiations.
func TestNegotiationAccounts(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "Hoi"})
	if _, err := s.RecordIncoming(ctx, id, Incoming{Kind: buyer.SendMessage, Text: "Ja?", ExternalID: "t-4"}, now); err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{
		`UPDATE users SET blocked_at = now() WHERE id = $1`,
		`UPDATE users SET role = 'user' WHERE id = $1`,
		`UPDATE users SET deleted_at = now() WHERE id = $1`,
	} {
		execSQL(t, s, change, admin)
		if _, err := s.ClaimNegotiation(ctx, "agent", now, testLease); !errors.Is(err, ErrNoNegotiation) {
			t.Errorf("%s: claimed %v", change, err)
		}
		if _, err := s.ClaimAction(ctx, "sender", now, testLease); !errors.Is(err, ErrNoAction) {
			t.Errorf("%s: action claimed %v", change, err)
		}
		execSQL(t, s, `UPDATE users SET blocked_at = NULL, role = 'admin', deleted_at = NULL WHERE id = $1`, admin)
	}
	err := s.InTx(ctx, func(q *db.Queries) error {
		account, err := q.LockAccount(ctx, admin)
		if err != nil {
			return err
		}
		return s.deleteAccount(ctx, q, account, true, "https://monitor.example/", now)
	})
	if err != nil {
		t.Fatal(err)
	}
	var state, reason string
	if err := s.DB.QueryRow(ctx, `SELECT n.state, e.reason FROM negotiations n JOIN negotiation_events e ON e.negotiation_id = n.id AND e.seq = n.event_seq WHERE n.id = $1`, id).Scan(&state, &reason); err != nil {
		t.Fatal(err)
	}
	if state != "stopped" || reason != ReasonAccountDeleted {
		t.Fatalf("after deleting the account: %s %q", state, reason)
	}
}

// A send whose lease ran out on a negotiation that was paused meanwhile can't
// be sent again: it ends as failed ("unsure") instead of holding its account,
// and the account's other negotiations send again.
func TestStaleSendingAction(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	paused := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	other := startNegotiation(t, s, newNegotiation(admin, watch, "m2"), now)
	queueStep(t, s, paused, now, buyer.Send{Kind: buyer.SendMessage, Text: "Hoi een"})
	stuck, err := s.ClaimAction(ctx, "sender", now, testLease)
	if err != nil || stuck.NegotiationID != paused {
		t.Fatalf("claimed %+v %v", stuck, err)
	}
	// The sender crashes; the user pauses the negotiation meanwhile.
	if err := s.PauseNegotiation(ctx, admin, paused, now); err != nil {
		t.Fatal(err)
	}
	queueStep(t, s, other, now, buyer.Send{Kind: buyer.SendMessage, Text: "Hoi twee"})
	// Another account sends meanwhile: the stuck one holds only its own.
	second, err := s.CreateAccount("tweede@voorbeeld.nl", "long enough password", "nl")
	if err != nil {
		t.Fatal(err)
	}
	buyerAdmin(t, s, second)
	secondWatch := newWatch(t, s, manualTestConfig())
	execSQL(t, s, `UPDATE watches SET user_id = $2 WHERE id = $1`, secondWatch.WatchID, second)
	elsewhere := startNegotiation(t, s, newNegotiation(second, secondWatch.WatchID, "m3"), now)
	queueStep(t, s, elsewhere, now, buyer.Send{Kind: buyer.SendMessage, Text: "Hoi drie"})
	if a := sendNext(t, s, now, ActionResult{Sent: true}); a.NegotiationID != elsewhere {
		t.Fatalf("sent %+v, want the other account's", a)
	}
	// While the lease runs, the account waits.
	if _, err := s.ClaimAction(ctx, "sender", now, testLease); !errors.Is(err, ErrNoAction) {
		t.Fatalf("a second action of the account while one is sending: %v", err)
	}
	later := now.Add(testLease + time.Second)
	if a := sendNext(t, s, later, ActionResult{Sent: true}); a.NegotiationID != other || a.Unsure {
		t.Fatalf("after the lease ran out: %+v", a)
	}
	var status, reason string
	if err := s.DB.QueryRow(ctx, `SELECT status, error FROM buyer_actions WHERE id = $1`, stuck.ID).Scan(&status, &reason); err != nil || status != "failed" || reason != ReasonUnsure {
		t.Fatalf("the stuck action: %s %q %v", status, reason, err)
	}
	if kinds := eventKinds(t, s, paused); kinds[len(kinds)-1] != "action_failed" {
		t.Fatalf("events %v", kinds)
	}
	if err := s.FinishAction(ctx, stuck.ID, stuck.ClaimID, ActionResult{Sent: true}, later); !errors.Is(err, ErrActionClaimLost) {
		t.Fatalf("the crashed sender finishing late: %v", err)
	}
}

// A worker that crashes without letting go: once its lease ran out, the
// negotiation is claimed again, with nothing else waking it.
func TestExpiredClaimIsTakenAgain(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	crashed := mustClaim(t, s, "a", now)
	if _, err := s.ClaimNegotiation(ctx, "b", now.Add(testLease-time.Second), testLease); !errors.Is(err, ErrNoNegotiation) {
		t.Fatalf("claimed while the lease runs: %v", err)
	}
	again := mustClaim(t, s, "b", now.Add(testLease+time.Second))
	if again.ID != id || again.ClaimID == crashed.ClaimID {
		t.Fatalf("claimed %+v", again)
	}
	if err := s.ReleaseNegotiation(ctx, id, crashed.ClaimID, nil, now); !errors.Is(err, ErrClaimLost) {
		t.Fatalf("the crashed claim: %v", err)
	}
	// Let go properly, it isn't due any more.
	if err := s.ReleaseNegotiation(ctx, id, again.ClaimID, nil, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimNegotiation(ctx, "c", now.Add(24*time.Hour), testLease); !errors.Is(err, ErrNoNegotiation) {
		t.Fatalf("claimed after a proper release: %v", err)
	}
}

// The first message goes out while a question is open: the negotiation goes
// back to contacted, not found. A seller who writes first moves it on too.
func TestFirstMessageWhileAsking(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "Hoi"})
	a := askPrice(t, s, id, now, 20000)
	sendNext(t, s, now, ActionResult{Sent: true})
	if _, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: a.ID, Account: admin, Answer: buyer.No, Via: buyer.Dashboard}, now); err != nil {
		t.Fatal(err)
	}
	if state := negotiationState(t, s, id); state != "contacted" {
		t.Fatalf("after the answer: %s, want contacted", state)
	}

	early := startNegotiation(t, s, newNegotiation(admin, watch, "m2"), now)
	if _, err := s.RecordIncoming(ctx, early, Incoming{Kind: buyer.SendMessage, Text: "Interesse?", ExternalID: "t-5"}, now); err != nil {
		t.Fatal(err)
	}
	if state := negotiationState(t, s, early); state != "negotiating" {
		t.Fatalf("after the seller wrote first: %s, want negotiating", state)
	}
}

// Answering and deleting the account at the same moment: they take the
// account and the negotiation in the same order, so neither deadlocks.
func TestAnswerWhileDeletingTheAccount(t *testing.T) {
	s, _, _, now := buyerStore(t)
	ctx := t.Context()
	for round := range 8 {
		account, err := s.CreateAccount(fmt.Sprintf("koper%d@voorbeeld.nl", round), "long enough password", "nl")
		if err != nil {
			t.Fatal(err)
		}
		buyerAdmin(t, s, account)
		w := newWatch(t, s, manualTestConfig())
		execSQL(t, s, `UPDATE watches SET user_id = $2 WHERE id = $1`, w.WatchID, account)
		// On sale with the Koopregels saved: a yes that wins the race is
		// re-checked against both (#132).
		onSale(t, w, w.WatchID, account, "m1", now)
		id := startNegotiation(t, s, newNegotiation(account, w.WatchID, "m1"), now)
		a := askPrice(t, s, id, now, 20000)
		var answerErr, deleteErr error
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			<-start
			_, answerErr = s.AnswerApproval(ctx, AnswerInput{ApprovalID: a.ID, Account: account, Answer: buyer.Yes, Via: buyer.Telegram}, now)
		})
		wg.Go(func() {
			<-start
			deleteErr = s.InTx(ctx, func(q *db.Queries) error {
				locked, err := q.LockAccount(ctx, account)
				if err != nil {
					return err
				}
				return s.deleteAccount(ctx, q, locked, true, "https://monitor.example/", now)
			})
		})
		close(start)
		wg.Wait()
		if deleteErr != nil || answerErr != nil && !errors.Is(answerErr, ErrApprovalCancelled) && !errors.Is(answerErr, ErrBuyerOff) {
			t.Fatalf("round %d: answer %v, delete %v", round, answerErr, deleteErr)
		}
		if state := negotiationState(t, s, id); state != "stopped" {
			t.Fatalf("round %d: %s after the delete", round, state)
		}
	}
}

// Events keep their order when many come in at once, and a message read
// twice is stored once.
func TestEventOrder(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			if _, err := s.RecordIncoming(ctx, id, Incoming{Kind: buyer.SendMessage, Text: fmt.Sprint("bericht ", i%10), ExternalID: fmt.Sprint("msg-", i%10)}, now); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	kinds := eventKinds(t, s, id) // checks seq 1, 2, 3, … without gaps
	if n := countRows(t, s, `SELECT count(*) FROM negotiation_events WHERE negotiation_id = $1 AND kind = 'message_in'`, id); n != 10 {
		t.Fatalf("%d messages, want 10; events %v", n, kinds)
	}
	var seq int64
	if err := s.DB.QueryRow(ctx, `SELECT event_seq FROM negotiations WHERE id = $1`, id).Scan(&seq); err != nil || seq != int64(len(kinds)) {
		t.Fatalf("event_seq %d, %d events", seq, len(kinds))
	}
}

func TestUpdateRules(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	c := mustClaim(t, s, "agent", now)
	if changed, err := s.UpdateRules(ctx, id, c.ClaimID, askRules(), now); err != nil || changed {
		t.Fatalf("same rules: %v %v", changed, err)
	}
	rules := config.DefaultBuyRules()
	rules.Mode, rules.Tone = config.BuyModeAsk, "kort"
	if changed, err := s.UpdateRules(ctx, id, c.ClaimID, rules, now); err != nil || !changed {
		t.Fatalf("new rules: %v %v", changed, err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM negotiation_events WHERE negotiation_id = $1 AND kind = 'rules'`, id); n != 2 {
		t.Fatalf("%d rules events, want the first copy and the change", n)
	}
	// The rules don't use the claim's step.
	if err := s.ApplyStep(ctx, id, c.ClaimID, buyer.Step{SeenSeq: c.EventSeq + 1, Reason: "nieuwe regels"}, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ReleaseNegotiation(ctx, id, c.ClaimID, nil, now); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `UPDATE negotiations SET wake_at = $2 WHERE id = $1`, id, now)
	if c := mustClaim(t, s, "agent", now); c.Rules.Mode != config.BuyModeAsk || c.Rules.Tone != "kort" {
		t.Fatalf("claimed with rules %+v", c.Rules)
	}
	// Rules this build can't read count as off.
	execSQL(t, s, `UPDATE negotiations SET rules = '{"version": 99}', locked_until = NULL, claim_id = NULL, locked_by = NULL, wake_at = $2 WHERE id = $1`, id, now)
	if c := mustClaim(t, s, "agent", now); c.Rules.On() {
		t.Fatalf("unreadable rules read as %+v", c.Rules)
	}
}

func TestNegotiationList(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	s.BuyerLimits.Open = 100
	ctx := t.Context()
	ids := []string{}
	for i := range NegotiationPage + 2 {
		ids = append(ids, startNegotiation(t, s, newNegotiation(admin, watch, fmt.Sprintf("m%d", i+1)), now))
	}
	if err := s.CancelNegotiation(ctx, admin, ids[0], now); err != nil {
		t.Fatal(err)
	}
	page, err := s.Negotiations(ctx, admin, ViewOpen, "", now)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != NegotiationPage || page.Next == "" || page.Items[0].ID != ids[len(ids)-1] || page.Items[0].Product != "ps5" || page.Items[0].LastEvent == nil {
		t.Fatalf("first page: %d items, next %q, first %+v", len(page.Items), page.Next, page.Items[0])
	}
	rest, err := s.Negotiations(ctx, admin, ViewOpen, page.Next, now)
	if err != nil || len(rest.Items) != 1 || rest.Next != "" || rest.Items[0].ID != ids[1] {
		t.Fatalf("second page: %+v %v", rest, err)
	}
	finished, err := s.Negotiations(ctx, admin, ViewFinished, "", now)
	if err != nil || len(finished.Items) != 1 || finished.Items[0].ID != ids[0] || finished.Items[0].FinishedMS == nil {
		t.Fatalf("finished: %+v %v", finished, err)
	}
	if _, err := s.Negotiations(ctx, admin, ViewOpen, "nope", now); !errors.Is(err, ErrNegotiationCursor) {
		t.Fatalf("bad cursor: %v", err)
	}
	other, err := s.CreateAccount("ander@voorbeeld.nl", "long enough password", "nl")
	if err != nil {
		t.Fatal(err)
	}
	if list, err := s.Negotiations(ctx, other, ViewOpen, "", now); err != nil || len(list.Items) != 0 {
		t.Fatalf("someone else's list: %+v %v", list, err)
	}
	if _, err := s.NegotiationDetail(ctx, other, ids[1], now); !errors.Is(err, ErrNegotiationNotFound) {
		t.Fatalf("someone else's negotiation: %v", err)
	}
	// An open question past its time reads as expired before anything
	// closed it.
	askPrice(t, s, ids[1], now, 100)
	detail, err := s.NegotiationDetail(ctx, admin, ids[1], now.Add(2*time.Hour))
	if err != nil || detail.Question == nil || detail.Question.Status != "expired" || detail.State != buyer.WaitingForYou {
		t.Fatalf("detail: %+v %v", detail, err)
	}
}

// Each period of negotiation_retention.go, at its edge.
func TestNegotiationRetention(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	day := 24 * time.Hour
	start := func(item string) string {
		id := startNegotiation(t, s, newNegotiation(admin, watch, item), now)
		if _, err := s.RecordIncoming(ctx, id, Incoming{Kind: buyer.SendMessage, Text: "Ophalen kan op Dorpsstraat 1", ExternalID: "t-6"}, now); err != nil {
			t.Fatal(err)
		}
		return id
	}
	finishedAt := func(id string, at time.Time) {
		if err := s.CancelNegotiation(ctx, admin, id, now); err != nil {
			t.Fatal(err)
		}
		execSQL(t, s, `UPDATE negotiations SET finished_at = $2, last_event_at = $2 WHERE id = $1`, id, at)
	}
	idle := start("m1")
	busy := start("m2")
	execSQL(t, s, `UPDATE negotiations SET last_event_at = $2 WHERE id = $1`, idle, now.Add(-NegotiationIdle-time.Hour))
	execSQL(t, s, `UPDATE negotiations SET last_event_at = $2 WHERE id = $1`, busy, now.Add(-NegotiationIdle+time.Hour))
	cleared, kept := start("m3"), start("m4")
	finishedAt(cleared, now.Add(-NegotiationTextRetention-time.Hour))
	finishedAt(kept, now.Add(-NegotiationTextRetention+time.Hour))
	gone, stays := start("m5"), start("m6")
	finishedAt(gone, now.Add(-NegotiationRetention-time.Hour))
	finishedAt(stays, now.Add(-NegotiationRetention+time.Hour))

	pruned, err := s.PruneNegotiations(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if pruned.Stopped != 1 || pruned.Deleted != 1 || pruned.Cleared != 3 {
		t.Fatalf("pruned %+v; want 1 stopped, 1 deleted, 3 cleared (the deleted one first)", pruned)
	}
	var reason string
	if err := s.DB.QueryRow(ctx, `SELECT e.reason FROM negotiations n JOIN negotiation_events e ON e.negotiation_id = n.id AND e.seq = n.event_seq WHERE n.id = $1 AND n.state = 'stopped'`, idle).Scan(&reason); err != nil || reason != ReasonIdle {
		t.Fatalf("idle: %q %v", reason, err)
	}
	if negotiationState(t, s, busy) != "negotiating" {
		t.Fatal("a negotiation that isn't idle yet was stopped")
	}
	texts := func(id string) int {
		return countRows(t, s, `SELECT count(*) FROM negotiation_events WHERE negotiation_id = $1 AND body <> ''`, id)
	}
	if texts(cleared) != 0 || texts(kept) == 0 || texts(stays) != 0 {
		t.Fatalf("texts left: cleared %d, kept %d, a year old %d", texts(cleared), texts(kept), texts(stays))
	}
	if countRows(t, s, `SELECT count(*) FROM negotiations WHERE id = $1`, gone) != 0 || countRows(t, s, `SELECT count(*) FROM negotiation_events WHERE negotiation_id = $1`, gone) != 0 {
		t.Fatal("the negotiation that ended a year ago is still there")
	}
	if countRows(t, s, `SELECT count(*) FROM negotiations WHERE id = $1`, stays) != 1 {
		t.Fatal("deleted before the year was up")
	}
	again, err := s.PruneNegotiations(ctx, now)
	if err != nil || again != (PrunedNegotiations{}) {
		t.Fatalf("again: %+v %v", again, err)
	}
	// A seller who writes after the end: blanked the next night too.
	if _, err := s.RecordIncoming(ctx, cleared, Incoming{Kind: buyer.SendMessage, Text: "Nog interesse? 06-12345678", ExternalID: "t-7"}, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if again, err := s.PruneNegotiations(ctx, now.Add(2*time.Minute)); err != nil || again.Cleared != 1 || texts(cleared) != 0 {
		t.Fatalf("a late message: %+v %v, %d texts", again, err, texts(cleared))
	}
	// The periods the privacy text and docs/LEGITIMATE-INTEREST.md name.
	if NegotiationTextRetention != 90*day || NegotiationRetention != 365*day || NegotiationIdle != 30*day {
		t.Fatal("a retention period changed: change docs/BUYER.md, docs/LEGITIMATE-INTEREST.md and the privacy text with it")
	}
}

// forget-seller deletes the negotiations with the seller, by seller ID and by
// their listings.
func TestForgetSellerNegotiations(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	mustRecord(t, s, []marktplaats.Product{sellerProduct("m5", 5, "Piet")}, manualTestConfig(), now)
	bySeller := newNegotiation(admin, watch, "m9")
	bySeller.SellerID = ptr(int64(5))
	byListing := newNegotiation(admin, watch, "m5")
	byListing.SellerID = nil
	other := newNegotiation(admin, watch, "m6")
	startNegotiation(t, s, bySeller, now)
	startNegotiation(t, s, byListing, now)
	stays := startNegotiation(t, s, other, now)
	forgot, err := s.ForgetSeller(ctx, 5, now, false)
	if err != nil || forgot.Negotiations != 2 {
		t.Fatalf("forgot %+v %v", forgot, err)
	}
	if countRows(t, s, `SELECT count(*) FROM negotiations`) != 1 || countRows(t, s, `SELECT count(*) FROM negotiations WHERE id = $1`, stays) != 1 {
		t.Fatal("the wrong negotiations went")
	}
}

// An action knows the question whose answer queued it, from its send key, so
// a check (#84) or the dashboard (#80) can tell a yes's bid and the user's own
// words from what the AI queued on its own.
func TestActionsKnowTheirApproval(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	onSale(t, s, watch, admin, "m100", now)
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m100"), now)
	c := mustClaim(t, s, "agent", now)
	if err := s.ApplyStep(t.Context(), c.ID, c.ClaimID, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Hoi, is hij er nog?"}}, SeenSeq: c.EventSeq}, nil, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ReleaseNegotiation(t.Context(), c.ID, c.ClaimID, nil, now); err != nil {
		t.Fatal(err)
	}
	yes := askPrice(t, s, id, now.Add(time.Second), 27000)
	if _, err := s.AnswerApproval(t.Context(), AnswerInput{ApprovalID: yes.ID, Account: admin, Answer: buyer.Yes, Via: buyer.Dashboard}, now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	write := askPrice(t, s, id, now.Add(3*time.Second), 28000)
	if _, err := s.AnswerApproval(t.Context(), AnswerInput{ApprovalID: write.ID, Account: admin, Answer: buyer.Write, Text: "Zelf geschreven", Via: buyer.Dashboard}, now.Add(4*time.Second)); err != nil {
		t.Fatal(err)
	}
	d, err := s.NegotiationDetail(t.Context(), admin, id, now.Add(5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, a := range d.Actions {
		got[string(a.Kind)+":"+a.Text] = a.ApprovalID
		if a.QueuedAt.IsZero() {
			t.Errorf("%s has no QueuedAt", a.ID)
		}
	}
	want := map[string]string{"message:Hoi, is hij er nog?": "", "bid:": yes.ID, "message:Zelf geschreven": write.ID}
	if !maps.Equal(got, want) {
		t.Fatalf("approval of each action: %v, want %v", got, want)
	}
}

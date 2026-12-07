package store

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/i18n"
)

// pauseReason reads why negotiation id is paused: "" when it runs.
func pauseReason(t *testing.T, s *Store, id string) string {
	t.Helper()
	var reason *string
	if err := s.DB.QueryRow(t.Context(), `SELECT pause_reason FROM negotiations WHERE id = $1`, id).Scan(&reason); err != nil {
		t.Fatal(err)
	}
	if reason == nil {
		return ""
	}
	return *reason
}

// notices counts the account's buyer notices of kind.
func notices(t *testing.T, s *Store, account, kind string) int {
	t.Helper()
	return countRows(t, s, `SELECT count(*) FROM buyer_notices WHERE user_id = $1 AND kind = $2`, account, kind)
}

// claimNext claims the next action, or fails.
func claimNext(t *testing.T, s *Store, now time.Time) ClaimedAction {
	t.Helper()
	a, err := s.ClaimAction(t.Context(), "sender", now, testLease)
	if err != nil {
		t.Fatalf("ClaimAction: %v", err)
	}
	return a
}

func noAction(t *testing.T, s *Store, now time.Time, why string) {
	t.Helper()
	if a, err := s.ClaimAction(t.Context(), "sender", now, testLease); !errors.Is(err, ErrNoAction) {
		t.Fatalf("%s: claimed %+v, %v", why, a, err)
	}
}

// A new admin starts with the buyer off (fail closed). An admin's switch
// turns it on; off pauses what runs, and on again lets it go on.
func TestBuyerOffByDefault(t *testing.T) {
	s, admin, _, now := buyerStore(t)
	ctx := t.Context()
	other, err := s.CreateAccount("nieuw@voorbeeld.nl", "een-lang-wachtwoord-1", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `UPDATE users SET role = 'admin' WHERE id = $1`, other)
	watch := newWatchOf(t, s, other)
	if _, _, err := s.StartNegotiation(ctx, newNegotiation(other, watch, "m1"), now); !errors.Is(err, ErrBuyerOff) {
		t.Fatalf("a new admin's start: %v", err)
	}
	if st, err := s.BuyerStatus(ctx, other, now); err != nil || !st.Allowed || st.Enabled || st.On {
		t.Fatalf("status %+v, %v", st, err)
	}
	if err := s.SetBuyerEnabled(ctx, admin, other, true, now); err != nil {
		t.Fatal(err)
	}
	id := startNegotiation(t, s, newNegotiation(other, watch, "m1"), now)
	if err := s.SetBuyerEnabled(ctx, admin, other, false, now); err != nil {
		t.Fatal(err)
	}
	if got := pauseReason(t, s, id); got != PauseByOff {
		t.Fatalf("switched off: paused for %q", got)
	}
	if err := s.SetBuyerEnabled(ctx, admin, other, true, now); err != nil {
		t.Fatal(err)
	}
	if got := pauseReason(t, s, id); got != "" {
		t.Fatalf("switched on again: paused for %q", got)
	}
	if notices(t, s, other, "enabled") != 2 || notices(t, s, other, "disabled") != 1 {
		t.Fatal("the switches weren't told")
	}
	// An account that may not have the buyer can't be switched on.
	user, err := s.CreateAccount("gewoon@voorbeeld.nl", "een-lang-wachtwoord-1", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetBuyerEnabled(ctx, admin, user, true, now); !errors.Is(err, ErrBuyerOff) {
		t.Fatalf("a normal account switched on: %v", err)
	}
}

// After a stop nothing goes out: not what was queued (a yes given earlier,
// the user's own, the AI's), not an action a sender already claimed, and no
// new start or step. A resume lets on only what the stop paused.
func TestStopBuyerStopsEverything(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	queued := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, queued, now, buyer.Send{Kind: buyer.SendMessage, Text: "een"}, buyer.Send{Kind: buyer.SendMessage, Text: "twee"})
	onSale(t, s, watch, admin, "m2", now)
	asked := startNegotiation(t, s, newNegotiation(admin, watch, "m2"), now)
	approval := askPrice(t, s, asked, now, 25000)
	if _, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: approval.ID, Account: admin, Answer: buyer.Yes, Via: buyer.Dashboard}, now); err != nil {
		t.Fatal(err)
	}
	mine := startNegotiation(t, s, newNegotiation(admin, watch, "m3"), now)
	if err := s.PauseNegotiation(ctx, admin, mine, now); err != nil {
		t.Fatal(err)
	}
	claimed := claimNext(t, s, now)

	paused, err := s.StopBuyer(ctx, admin, ViaDashboard, 0, now)
	if err != nil || paused != 2 {
		t.Fatalf("paused %d, %v; want 2", paused, err)
	}
	if err := s.ActionSendable(ctx, claimed.ID, claimed.ClaimID, now); !errors.Is(err, ErrActionStopped) {
		t.Fatalf("a claimed action after the stop: %v", err)
	}
	noAction(t, s, now.Add(time.Minute), "after the stop")
	if n := countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE status = 'pending'`); n != 0 {
		t.Fatalf("%d actions still queued", n)
	}
	if _, _, err := s.StartNegotiation(ctx, newNegotiation(admin, watch, "m4"), now); !errors.Is(err, ErrBuyerStopped) {
		t.Fatalf("a start after the stop: %v", err)
	}
	if err := s.ResumeNegotiation(ctx, admin, queued, now); !errors.Is(err, ErrBuyerStopped) {
		t.Fatalf("a negotiation resumed by hand while stopped: %v", err)
	}
	if st, err := s.BuyerStatus(ctx, admin, now); err != nil || !st.Stopped || st.StoppedVia != ViaDashboard || st.On {
		t.Fatalf("status %+v, %v", st, err)
	}
	if notices(t, s, admin, "stopped") != 1 {
		t.Fatal("a stop from the dashboard isn't told in Telegram")
	}

	resumed, err := s.ResumeBuyer(ctx, admin, ViaDashboard, 0, 0, now)
	if err != nil || resumed != 2 {
		t.Fatalf("resumed %d, %v; want 2", resumed, err)
	}
	if got := pauseReason(t, s, mine); got != PauseByUser {
		t.Fatalf("the user's own pause: %q", got)
	}
	if got := pauseReason(t, s, queued); got != "" {
		t.Fatalf("the stopped one: %q", got)
	}
	// What was cancelled stays cancelled: the AI decides again.
	noAction(t, s, now.Add(time.Minute), "after the resume")
}

// A stop through Telegram or a key is a stop like any other; stopping twice
// pauses nothing more, and a stop for a malformed account is refused.
func TestStopBuyerTwice(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	if n, err := s.StopBuyer(ctx, admin, ViaMCP, 0, now); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if n, err := s.StopBuyer(ctx, admin, ViaTelegram, 0, now); err != nil || n != 0 {
		t.Fatalf("again: %d %v", n, err)
	}
	if st, _ := s.BuyerStatus(ctx, admin, now); st.StoppedVia != ViaMCP {
		t.Fatalf("stopped via %q", st.StoppedVia)
	}
}

// The admin's stop for everyone pauses every account's negotiations and
// blocks every start; its resume leaves an account's own stop alone.
func TestStopBuyerForAll(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	other, otherWatch := secondAdmin(t, s)
	mine := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	theirs := startNegotiation(t, s, newNegotiation(other, otherWatch, "m2"), now)
	if err := s.StopBuyerForAll(ctx, admin, true, now); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{mine, theirs} {
		if got := pauseReason(t, s, id); got != PauseForAll {
			t.Fatalf("%s paused for %q", id, got)
		}
	}
	if _, _, err := s.StartNegotiation(ctx, newNegotiation(other, otherWatch, "m3"), now); !errors.Is(err, ErrBuyerStopped) {
		t.Fatalf("a start while stopped for all: %v", err)
	}
	if _, err := s.StopBuyer(ctx, other, ViaTelegram, 0, now); err != nil {
		t.Fatal(err)
	}
	if err := s.StopBuyerForAll(ctx, admin, false, now); err != nil {
		t.Fatal(err)
	}
	if got := pauseReason(t, s, mine); got != "" {
		t.Fatalf("mine after the resume: %q", got)
	}
	if got := pauseReason(t, s, theirs); got == "" {
		t.Fatal("the account's own stop was lifted by the resume for all")
	}
	if notices(t, s, admin, "all_stopped") != 1 || notices(t, s, other, "all_resumed") != 1 {
		t.Fatal("not every account was told")
	}
}

// A product's pause holds its negotiations and its starts, not another
// product's; only its owner pauses it.
func TestPauseProductBuyer(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	otherWatch := newWatchOf(t, s, admin)
	held := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	free := startNegotiation(t, s, newNegotiation(admin, otherWatch, "m2"), now)
	other, _ := secondAdmin(t, s)
	if err := s.PauseProductBuyer(ctx, other, watch, true, now); !errors.Is(err, ErrNegotiationProduct) {
		t.Fatalf("someone else's product: %v", err)
	}
	if err := s.PauseProductBuyer(ctx, admin, watch, true, now); err != nil {
		t.Fatal(err)
	}
	if pauseReason(t, s, held) != PauseByProduct || pauseReason(t, s, free) != "" {
		t.Fatal("the wrong negotiations paused")
	}
	if _, _, err := s.StartNegotiation(ctx, newNegotiation(admin, watch, "m3"), now); !errors.Is(err, ErrBuyerStopped) {
		t.Fatalf("a start for a paused product: %v", err)
	}
	// A stop on top: the product's resume doesn't lift it.
	if _, err := s.StopBuyer(ctx, admin, ViaDashboard, 0, now); err != nil {
		t.Fatal(err)
	}
	if err := s.PauseProductBuyer(ctx, admin, watch, false, now); err != nil {
		t.Fatal(err)
	}
	if pauseReason(t, s, held) == "" {
		t.Fatal("the product's resume lifted the account's stop")
	}
	if _, err := s.ResumeBuyer(ctx, admin, ViaDashboard, 0, 0, now); err != nil {
		t.Fatal(err)
	}
	if pauseReason(t, s, held) != "" || pauseReason(t, s, free) != "" {
		t.Fatal("still paused after both resumes")
	}
}

// The open cap refuses a new negotiation, not one already open for the
// listing, and notes the hit once a day.
func TestOpenCap(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	s.BuyerLimits.Open = 2
	first := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	startNegotiation(t, s, newNegotiation(admin, watch, "m2"), now)
	for range 2 {
		if _, _, err := s.StartNegotiation(ctx, newNegotiation(admin, watch, "m3"), now); !errors.Is(err, ErrBuyerOpenCap) {
			t.Fatalf("a third: %v", err)
		}
	}
	if id, created, err := s.StartNegotiation(ctx, newNegotiation(admin, watch, "m1"), now); err != nil || created || id != first {
		t.Fatalf("the open one again: %s %v %v", id, created, err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM buyer_notices WHERE user_id = $1 AND kind = 'cap_hit' AND data->>'cap' = 'open'`, admin); n != 1 {
		t.Fatalf("%d cap notices, want 1", n)
	}
}

// The message and bid caps hold what is over them back until the day has
// room, and each counts only its own kind.
func TestMessageAndBidCaps(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	s.BuyerLimits.Messages, s.BuyerLimits.Bids = 1, 1
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "een"}, buyer.Send{Kind: buyer.SendBid, AmountCents: 100},
		buyer.Send{Kind: buyer.SendMessage, Text: "twee"}, buyer.Send{Kind: buyer.SendBid, AmountCents: 200})
	sent := []string{}
	for range 2 {
		a := sendNext(t, s, now, ActionResult{Sent: true})
		sent = append(sent, fmt.Sprintf("%s %s %d", a.Kind, a.Text, a.AmountCents))
	}
	if want := "message een 0,bid  100"; strings.Join(sent, ",") != want {
		t.Fatalf("sent %q", sent)
	}
	noAction(t, s, now.Add(time.Minute), "over both caps")
	// A day later there is room again (and the held ones haven't expired:
	// BuyerLimits.HeldFor is longer than this test's day).
	s.BuyerLimits.HeldFor = 48 * time.Hour
	later := now.Add(24*time.Hour + time.Minute)
	if a := sendNext(t, s, later, ActionResult{Sent: true}); a.Text != "twee" {
		t.Fatalf("next day: %+v", a)
	}
}

// An action held back longer than HeldFor no longer fits the thread: it
// fails as expired, and nothing of it goes out.
func TestHeldActionsExpire(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	s.BuyerLimits.Messages = 1
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "een"}, buyer.Send{Kind: buyer.SendMessage, Text: "twee"})
	sendNext(t, s, now, ActionResult{Sent: true})
	noAction(t, s, now.Add(DefaultHeldFor+25*time.Hour), "a held message")
	var status, reason string
	if err := s.DB.QueryRow(t.Context(), `SELECT status, error FROM buyer_actions WHERE negotiation_id = $1 AND body = 'twee'`, id).Scan(&status, &reason); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || reason != ReasonExpired {
		t.Fatalf("held message: %s %q", status, reason)
	}
}

// The spend cap counts every bid the AI made that may still bind (a bid
// withdrawn later included) and every price agreed; a step past it is
// refused, and a yes from the user isn't held by it.
func TestSpendCap(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	view, err := s.BuyerAccount(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	settings := view.Settings
	settings.SpendCapDayCents = ptr(int64(30000))
	if _, err := s.SaveBuyerAccount(ctx, admin, settings, view.Revision); err != nil {
		t.Fatal(err)
	}
	if notices(t, s, admin, "caps") != 1 {
		t.Fatal("a cap change isn't told")
	}
	first := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, first, now, buyer.Send{Kind: buyer.SendBid, AmountCents: 20000})
	sendNext(t, s, now, ActionResult{Sent: true})
	// The bid is withdrawn later: it still counts, the seller may have seen it.
	queueStep(t, s, first, now, buyer.Send{Kind: buyer.SendWithdrawBid})
	sendNext(t, s, now, ActionResult{Sent: true})

	second := startNegotiation(t, s, newNegotiation(admin, watch, "m2"), now)
	if caps, err := s.BuyerCaps(ctx, admin, second, now); err != nil || caps.SpendRoom == nil || *caps.SpendRoom != 10000 {
		t.Fatalf("room %+v, %v", caps, err)
	}
	dueOnly(t, s, second, now)
	c := mustClaim(t, s, "agent", now)
	if err := s.ApplyStep(ctx, second, c.ClaimID, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendBid, AmountCents: 15000}}, SeenSeq: c.EventSeq}, nil, now); !errors.Is(err, ErrBuyerSpendCap) {
		t.Fatalf("a bid past the cap: %v", err)
	}
	if err := s.ApplyStep(ctx, second, c.ClaimID, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendBid, AmountCents: 10000}}, SeenSeq: c.EventSeq}, nil, now); err != nil {
		t.Fatalf("a bid that fits: %v", err)
	}
	if err := s.ReleaseNegotiation(ctx, second, c.ClaimID, nil, now); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM buyer_notices WHERE user_id = $1 AND kind = 'cap_hit' AND data->>'cap' = 'spend'`, admin); n != 1 {
		t.Fatalf("%d spend notices", n)
	}
	// The user's yes to a bid past the cap is theirs: it goes.
	onSale(t, s, watch, admin, "m3", now)
	third := startNegotiation(t, s, newNegotiation(admin, watch, "m3"), now)
	approval := askPrice(t, s, third, now, 25000)
	if _, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: approval.ID, Account: admin, Answer: buyer.Yes, Via: buyer.Dashboard}, now); err != nil {
		t.Fatalf("a yes past the cap: %v", err)
	}
}

// A bid the AI queued that fits no more when it is about to go out (the cap
// lowered meanwhile) doesn't go.
func TestSpendCapAtTheSend(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendBid, AmountCents: 20000})
	view, err := s.BuyerAccount(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	settings := view.Settings
	settings.SpendCapDayCents = ptr(int64(10000))
	if _, err := s.SaveBuyerAccount(ctx, admin, settings, view.Revision); err != nil {
		t.Fatal(err)
	}
	a := claimNext(t, s, now)
	if err := s.ActionSendable(ctx, a.ID, a.ClaimID, now); !errors.Is(err, ErrActionOverCap) {
		t.Fatalf("an AI bid past a lowered cap: %v", err)
	}
}

// The AI's first message carries the line that an AI wrote it, with the
// account's first name; the next ones don't, nor the user's own.
func TestDisclosure(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	s.BuyerLimits.Disclosure = DisclosureFirst
	view, err := s.BuyerAccount(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	settings := view.Settings
	settings.FirstName = "Sam"
	if _, err := s.SaveBuyerAccount(ctx, admin, settings, view.Revision); err != nil {
		t.Fatal(err)
	}
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "Hoi"}, buyer.Send{Kind: buyer.SendMessage, Text: "Nog een"})
	first := sendNext(t, s, now, ActionResult{Sent: true})
	if want := "Hoi\n\n(Dit bericht is opgesteld door de AI-assistent van Sam.)"; first.Text != want {
		t.Fatalf("first message %q", first.Text)
	}
	if next := sendNext(t, s, now, ActionResult{Sent: true}); next.Text != "Nog een" {
		t.Fatalf("second message %q", next.Text)
	}
	if DisclosureLine("") != "(Dit bericht is opgesteld door een AI-assistent.)" {
		t.Fatal(DisclosureLine(""))
	}
}

// Every step in the log says what allowed it: the rules or a yes.
func TestLogSaysWhatAllowedAStep(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	onSale(t, s, watch, admin, "m1", now)
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "Hoi"})
	approval := askPrice(t, s, id, now, 25000)
	if _, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: approval.ID, Account: admin, Answer: buyer.Yes, Via: buyer.Dashboard}, now); err != nil {
		t.Fatal(err)
	}
	rules := map[string]int{}
	rows, err := s.DB.Query(ctx, `SELECT data->>'rule' FROM negotiation_events WHERE negotiation_id = $1 AND kind = 'reason' AND data ? 'rule'`, id)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var rule string
		if err := rows.Scan(&rule); err != nil {
			t.Fatal(err)
		}
		rules[rule]++
	}
	if rows.Err() != nil || rules[RuleAuto] != 1 || rules[RuleYes] != 1 {
		t.Fatalf("rules in the log: %v %v", rules, rows.Err())
	}
}

// Saving a product's max or mode leaves a notice for Telegram (#93 Q5); a
// save that changes neither doesn't.
func TestRulesNotice(t *testing.T) {
	s, admin, watch, _ := buyerStore(t)
	ctx := t.Context()
	view, err := s.BuyRules(ctx, watch, admin)
	if err != nil {
		t.Fatal(err)
	}
	rules := view.Rules
	rules.Mode = config.BuyModeAsk
	rules.Price.MaxCents = ptr(int64(25000))
	saved, err := s.SaveBuyRules(ctx, watch, admin, rules, view.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveBuyRules(ctx, watch, admin, rules, saved.Revision); err != nil {
		t.Fatal(err)
	}
	if n := notices(t, s, admin, "rules"); n != 1 {
		t.Fatalf("%d rules notices, want 1", n)
	}
	// Bidding on listings switched on, its max taken from the product's:
	// no max changes, but the user is told.
	rules.BidListings.Allowed = true
	if _, err := s.SaveBuyRules(ctx, watch, admin, rules, saved.Revision+1); err != nil {
		t.Fatal(err)
	}
	if n := notices(t, s, admin, "rules"); n != 2 {
		t.Fatalf("%d rules notices, want 2", n)
	}
}

func TestBuyerLimitsFromEnv(t *testing.T) {
	env := func(pairs map[string]string) func(string) string {
		return func(name string) string { return pairs[name] }
	}
	l, err := BuyerLimitsFromEnv(env(map[string]string{"BUYER_MESSAGE_DAY_CAP": "5", "BUYER_BID_DAY_CAP": "3", "BUYER_OPEN_CAP": "2",
		"BUYER_HELD_FOR": "2h", "BUYER_AI_DISCLOSURE": "off"}))
	if err != nil || l != (BuyerLimits{Messages: 5, Bids: 3, Open: 2, HeldFor: 2 * time.Hour, Disclosure: DisclosureOff}) {
		t.Fatalf("%+v %v", l, err)
	}
	// Unset, the disclosure is off (#71 Q19 C).
	if d := (&Store{}).limits().Disclosure; d != DisclosureOff {
		t.Fatalf("default disclosure %q, want off", d)
	}
	if l, err := BuyerLimitsFromEnv(env(nil)); err != nil || l != (BuyerLimits{}) {
		t.Fatalf("empty: %+v %v", l, err)
	}
	for name, value := range map[string]string{"BUYER_MESSAGE_DAY_CAP": "0", "BUYER_BID_DAY_CAP": "1001", "BUYER_OPEN_CAP": "x",
		"BUYER_HELD_FOR": "1m", "BUYER_AI_DISCLOSURE": "always"} {
		if _, err := BuyerLimitsFromEnv(env(map[string]string{name: value})); err == nil {
			t.Errorf("%s=%s accepted", name, value)
		}
	}
}

// setDaySpendCap sets the account's spend cap a day.
func setDaySpendCap(t *testing.T, s *Store, account string, cents int64) {
	t.Helper()
	view, err := s.BuyerAccount(t.Context(), account)
	if err != nil {
		t.Fatal(err)
	}
	settings := view.Settings
	settings.SpendCapDayCents = ptr(cents)
	if _, err := s.SaveBuyerAccount(t.Context(), account, settings, view.Revision); err != nil {
		t.Fatal(err)
	}
}

// A bid whose outcome is unknown may be live on Marktplaats: it still counts
// as money.
func TestSpendCapCountsAnUnsureBid(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	setDaySpendCap(t, s, admin, 10000)
	first := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, first, now, buyer.Send{Kind: buyer.SendBid, AmountCents: 9000})
	sendNext(t, s, now, ActionResult{Error: ReasonUnsure})
	second := startNegotiation(t, s, newNegotiation(admin, watch, "m2"), now)
	if caps, err := s.BuyerCaps(ctx, admin, second, now); err != nil || caps.SpendRoom == nil || *caps.SpendRoom != 1000 {
		t.Fatalf("room after an unsure bid: %+v, %v", caps, err)
	}
}

// An open bid counts however old it is (#71 Q15): a bid from last week in a
// negotiation still open uses up today's cap and this week's.
func TestSpendCapCountsAnOldOpenBid(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	setDaySpendCap(t, s, admin, 10000)
	first := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, first, now, buyer.Send{Kind: buyer.SendBid, AmountCents: 9000})
	sendNext(t, s, now, ActionResult{Sent: true})
	second := startNegotiation(t, s, newNegotiation(admin, watch, "m2"), now)
	for _, later := range []time.Duration{25 * time.Hour, 8 * 24 * time.Hour} {
		if caps, err := s.BuyerCaps(ctx, admin, second, now.Add(later)); err != nil || caps.SpendRoom == nil || *caps.SpendRoom != 1000 {
			t.Fatalf("room %s after an open bid: %+v, %v", later, caps, err)
		}
	}
}

// An agreed price counts while the negotiation is open, however old and
// however it was recorded (a user's jump to ordered writes no agreed event).
func TestSpendCapCountsAnOpenAgreedPrice(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	setDaySpendCap(t, s, admin, 10000)
	first := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	execSQL(t, s, `UPDATE negotiations SET agreed_cents = 9000 WHERE id = $1`, first)
	second := startNegotiation(t, s, newNegotiation(admin, watch, "m2"), now)
	if caps, err := s.BuyerCaps(t.Context(), admin, second, now.Add(8*24*time.Hour)); err != nil || caps.SpendRoom == nil || *caps.SpendRoom != 1000 {
		t.Fatalf("room after an open agreement: %+v, %v", caps, err)
	}
}

// An action claimed before a stop and handed back after it (a read failed
// before the send) is cancelled, not queued again: a resume never sends it.
func TestAClaimHandedBackAfterAStop(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "Hoi"})
	a := claimNext(t, s, now)
	if _, err := s.StopBuyer(ctx, admin, ViaDashboard, 0, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ReleaseAction(ctx, a.ID, a.ClaimID, now, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResumeBuyer(ctx, admin, ViaDashboard, 0, 0, now); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE id = $1 AND status = 'cancelled'`, a.ID); n != 1 {
		t.Fatal("a claim handed back after a stop isn't cancelled")
	}
}

// Account settings this build can't read leave no room to spend: caps of 0,
// so an AI bid becomes a question, never a bid without a cap.
func TestUnreadableSettingsFailClosed(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	setDaySpendCap(t, s, admin, 10000)
	execSQL(t, s, `UPDATE buyer_accounts SET settings = '{"version": 999}' WHERE user_id = $1`, admin)
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	if caps, err := s.BuyerCaps(t.Context(), admin, id, now); err != nil || caps.SpendRoom == nil || *caps.SpendRoom != 0 {
		t.Fatalf("room with unreadable settings: %+v, %v", caps, err)
	}
}

// /hervat from a chat that moved to another account (or was unlinked) before
// the resume's transaction resumes nothing; from the linked chat it does.
func TestResumeFromAMovedChat(t *testing.T) {
	s, admin, _, now := buyerStore(t)
	ctx := t.Context()
	const chat = 555
	execSQL(t, s, `INSERT INTO telegram_chats (user_id, chat_id, first_name, linked_at) VALUES ($1, $2, 'Sam', now())`, admin, chat)
	if _, err := s.StopBuyer(ctx, admin, ViaTelegram, 0, now); err != nil {
		t.Fatal(err)
	}
	other, _ := secondAdmin(t, s)
	execSQL(t, s, `UPDATE telegram_chats SET user_id = $1 WHERE chat_id = $2`, other, chat)
	if _, err := s.ResumeBuyer(ctx, admin, ViaTelegram, chat, 0, now); !errors.Is(err, ErrApprovalNotFound) {
		t.Fatalf("a resume from a moved chat: %v", err)
	}
	if st, err := s.BuyerStatus(ctx, admin, now); err != nil || !st.Stopped {
		t.Fatalf("status %+v, %v", st, err)
	}
	execSQL(t, s, `UPDATE telegram_chats SET user_id = $1 WHERE chat_id = $2`, admin, chat)
	if _, err := s.ResumeBuyer(ctx, admin, ViaTelegram, chat, 0, now); err != nil {
		t.Fatal(err)
	}
	if st, err := s.BuyerStatus(ctx, admin, now); err != nil || st.Stopped {
		t.Fatalf("status after a resume: %+v, %v", st, err)
	}
}

// What failed before it reached Marktplaats (stopped, cap, expired) uses up
// no cap: the account isn't locked out by what never went.
func TestHeldActionsDontUseTheCaps(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	s.BuyerLimits.Messages = 2
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "een"})
	sendNext(t, s, now, ActionResult{Error: ReasonStopped})
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "twee"})
	sendNext(t, s, now, ActionResult{Error: ReasonCap})
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "drie"})
	execSQL(t, s, `UPDATE buyer_actions SET status = 'failed', error = 'expired', finished_at = $1 WHERE body = 'drie'`, now)
	if caps, err := s.BuyerCaps(ctx, admin, id, now); err != nil || caps.Messages != 2 {
		t.Fatalf("messages left %+v, %v; want 2", caps, err)
	}
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "vier"})
	if a := sendNext(t, s, now, ActionResult{Sent: true}); a.Text != "vier" {
		t.Fatalf("held back by what never went: %+v", a)
	}
}

// A stop on a negotiation the user paused by hand still cancels what the
// user queued there, so nothing old goes out after a resume.
func TestStopAfterAHandPause(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "van mij"})
	execSQL(t, s, `UPDATE buyer_actions SET made_by = 'user' WHERE negotiation_id = $1`, id)
	if err := s.PauseNegotiation(ctx, admin, id, now); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE negotiation_id = $1 AND status = 'pending'`, id); n != 1 {
		t.Fatalf("a hand pause cancelled the user's own: %d pending", n)
	}
	if _, err := s.StopBuyer(ctx, admin, ViaDashboard, 0, now); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE negotiation_id = $1 AND status = 'pending'`, id); n != 0 {
		t.Fatalf("%d still queued after the stop", n)
	}
	if got := pauseReason(t, s, id); got != PauseByUser {
		t.Fatalf("the hand pause became %q", got)
	}
}

// An AI bid the spend caps refused right before it went out becomes a price
// question; a yes places it.
func TestCapAtTheSendAsks(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	onSale(t, s, watch, admin, "m1", now)
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendBid, AmountCents: 20000})
	setDaySpendCap(t, s, admin, 10000)
	a := claimNext(t, s, now)
	if err := s.ActionSendable(ctx, a.ID, a.ClaimID, now); !errors.Is(err, ErrActionOverCap) {
		t.Fatal(err)
	}
	if err := s.FinishAction(ctx, a.ID, a.ClaimID, ActionResult{Error: ReasonCap}, now); err != nil {
		t.Fatal(err)
	}
	var approval string
	if err := s.DB.QueryRow(ctx, `SELECT id FROM approvals WHERE negotiation_id = $1 AND status = 'open' AND kind = 'price' AND spends_money`, id).Scan(&approval); err != nil {
		t.Fatalf("no price question: %v", err)
	}
	if _, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: approval, Account: admin, Answer: buyer.Yes, Via: buyer.Dashboard}, now); err != nil {
		t.Fatal(err)
	}
	b := claimNext(t, s, now)
	if b.Kind != "bid" || b.AmountCents != 20000 {
		t.Fatalf("after the yes: %+v", b)
	}
	if err := s.ActionSendable(ctx, b.ID, b.ClaimID, now); err != nil {
		t.Fatalf("a yes is held to the caps: %v", err)
	}
}

// Stops and starts at once (R2): a start either fails as stopped or its
// negotiation ends up paused; nothing runs after the stop.
func TestStopRacesStart(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	s.BuyerLimits.Open = 100
	for round := range 10 {
		var wg sync.WaitGroup
		var id string
		var startErr error
		wg.Go(func() {
			id, _, startErr = s.StartNegotiation(ctx, newNegotiation(admin, watch, fmt.Sprintf("m%d", round+1)), now)
		})
		wg.Go(func() {
			if _, err := s.StopBuyer(ctx, admin, ViaDashboard, 0, now); err != nil {
				t.Error(err)
			}
		})
		wg.Wait()
		switch {
		case errors.Is(startErr, ErrBuyerStopped):
		case startErr != nil:
			t.Fatalf("round %d: %v", round, startErr)
		case pauseReason(t, s, id) != PauseByStop:
			t.Fatalf("round %d: a start that won runs after the stop", round)
		}
		if _, err := s.ResumeBuyer(ctx, admin, ViaDashboard, 0, 0, now); err != nil {
			t.Fatal(err)
		}
	}
}

// A stop and a yes at once: whichever is first, nothing is queued after the
// stop.
func TestStopRacesAYes(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	for round := range 8 {
		// On sale with the Koopregels saved: a yes that wins is re-checked
		// against both (#132).
		onSale(t, s, watch, admin, fmt.Sprintf("m%d", round+1), now)
		id := startNegotiation(t, s, newNegotiation(admin, watch, fmt.Sprintf("m%d", round+1)), now)
		approval := askPrice(t, s, id, now, 25000)
		var wg sync.WaitGroup
		wg.Go(func() {
			_, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: approval.ID, Account: admin, Answer: buyer.Yes, Via: buyer.Dashboard}, now)
			if err != nil && !errors.Is(err, ErrBuyerStopped) && !errors.Is(err, ErrApprovalCancelled) {
				t.Errorf("round %d: %v", round, err)
			}
		})
		wg.Go(func() {
			if _, err := s.StopBuyer(ctx, admin, ViaTelegram, 0, now); err != nil {
				t.Error(err)
			}
		})
		wg.Wait()
		if n := countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE status = 'pending'`); n != 0 {
			t.Fatalf("round %d: %d queued after the stop", round, n)
		}
		if _, err := s.ResumeBuyer(ctx, admin, ViaDashboard, 0, 0, now); err != nil {
			t.Fatal(err)
		}
		if err := s.CancelNegotiation(ctx, admin, id, now); err != nil {
			t.Fatal(err)
		}
	}
}

// The stops and resumes of every kind at once never deadlock: each locks
// app_state, the switch or the watch before a negotiation.
func TestStopsAndResumesDontDeadlock(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	s.BuyerLimits.Open = 100
	ids := []string{}
	for i := range 6 {
		ids = append(ids, startNegotiation(t, s, newNegotiation(admin, watch, fmt.Sprintf("m%d", i+1)), now))
	}
	ok := func(err error) {
		if err != nil && !errors.Is(err, ErrBuyerStopped) {
			t.Error(err)
		}
	}
	for range 5 {
		var wg sync.WaitGroup
		wg.Go(func() { ok(s.StopBuyerForAll(ctx, admin, true, now)) })
		wg.Go(func() { ok(s.PauseProductBuyer(ctx, admin, watch, true, now)) })
		wg.Go(func() { _, err := s.ResumeBuyer(ctx, admin, ViaDashboard, 0, 0, now); ok(err) })
		for _, id := range ids {
			wg.Go(func() { ok(s.ResumeNegotiation(ctx, admin, id, now)) })
		}
		wg.Go(func() { ok(s.StopBuyerForAll(ctx, admin, false, now)) })
		wg.Go(func() { ok(s.PauseProductBuyer(ctx, admin, watch, false, now)) })
		wg.Wait()
	}
}

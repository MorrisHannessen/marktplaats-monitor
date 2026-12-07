package store

import (
	"errors"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/i18n"
)

// agreedNegotiation is a negotiation at an agreed price of €250, released.
func agreedNegotiation(t *testing.T, s *Store, admin, watch, item string, now time.Time) string {
	t.Helper()
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, item), now)
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "Hoi"})
	sendNext(t, s, now, ActionResult{Sent: true, ExternalID: "msg-" + item})
	if _, err := s.RecordIncoming(ctx, id, Incoming{Kind: buyer.SendMessage, Text: "250 is goed", ExternalID: "in-" + item}, now); err != nil {
		t.Fatal(err)
	}
	if err := pickupStep(t, s, id, now, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Deal voor 250"}}, To: buyer.Agreed, AgreedCents: 25000}); err != nil {
		t.Fatal(err)
	}
	sendNext(t, s, now, ActionResult{Sent: true, ExternalID: "msg2-" + item})
	return id
}

// pickupStep claims negotiation id, applies step and lets it go.
func pickupStep(t *testing.T, s *Store, id string, now time.Time, step buyer.Step) error {
	t.Helper()
	dueOnly(t, s, id, now)
	c := mustClaim(t, s, "agent", now)
	if c.ID != id {
		t.Fatalf("claimed %s, want %s", c.ID, id)
	}
	step.SeenSeq = c.EventSeq
	err := s.ApplyStep(t.Context(), c.ID, c.ClaimID, step, nil, now)
	if releaseErr := s.ReleaseNegotiation(t.Context(), c.ID, c.ClaimID, nil, now); releaseErr != nil {
		t.Fatal(releaseErr)
	}
	return err
}

func planned(at time.Time) buyer.Step {
	return buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Tot dan!"}}, To: buyer.PickupPlanned,
		Pickup: &buyer.Pickup{At: at, Place: "Dorpsstraat 1, Utrecht", SellerName: "Jan"}}
}

func lastSeq(t *testing.T, s *Store, id, kind string) int64 {
	t.Helper()
	var seq int64
	if err := s.DB.QueryRow(t.Context(), `SELECT coalesce(max(seq), 0) FROM negotiation_events WHERE negotiation_id = $1 AND kind = $2`, id, kind).Scan(&seq); err != nil {
		t.Fatal(err)
	}
	return seq
}

func TestPlanPickup(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := agreedNegotiation(t, s, admin, watch, "m81", now)
	// In agreed a pickup comes with the move to pickup_planned only.
	moveOnly := planned(now.Add(24 * time.Hour))
	moveOnly.To = ""
	if err := pickupStep(t, s, id, now, moveOnly); !errors.Is(err, ErrNegotiationNotAllowed) {
		t.Fatalf("a pickup without the move: %v", err)
	}
	at := now.Add(24 * time.Hour).Truncate(time.Second)
	if err := pickupStep(t, s, id, now, planned(at)); err != nil {
		t.Fatal(err)
	}
	detail, err := s.NegotiationDetail(ctx, admin, id, now)
	if err != nil {
		t.Fatal(err)
	}
	if detail.State != (buyer.PickupPlanned) || detail.Pickup == nil || detail.Pickup.AtMS != at.UnixMilli() ||
		detail.Pickup.Place != "Dorpsstraat 1, Utrecht" || detail.Pickup.SellerName != "Jan" {
		t.Fatalf("planned: %s %+v", detail.State, detail.Pickup)
	}
	for _, e := range detail.Events {
		if e.Kind == eventPickup && (e.Body != "" || len(e.Data) == 0 || strings.Contains(string(e.Data), "Dorpsstraat")) {
			t.Fatalf("the pickup event holds more than its time: %+v", e)
		}
	}
	// The seller moves it: a step in pickup_planned with a new pickup.
	later := at.Add(24 * time.Hour)
	moved := planned(later)
	moved.To = ""
	if err := pickupStep(t, s, id, now, moved); err != nil {
		t.Fatal(err)
	}
	if detail, _ = s.NegotiationDetail(ctx, admin, id, now); detail.Pickup == nil || detail.Pickup.AtMS != later.UnixMilli() {
		t.Fatalf("moved: %+v", detail.Pickup)
	}
	// A second move to pickup_planned isn't a state move any more.
	if err := pickupStep(t, s, id, now, planned(later)); err == nil {
		t.Fatal("pickup_planned → pickup_planned was allowed")
	}
}

func TestPickupAnswers(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := agreedNegotiation(t, s, admin, watch, "m82", now)
	if err := s.CantMakePickup(ctx, admin, id, PickupVia{}, now); !errors.Is(err, ErrNoPickup) {
		t.Fatalf("can't make it without a pickup: %v", err)
	}
	if err := pickupStep(t, s, id, now, planned(now.Add(24*time.Hour))); err != nil {
		t.Fatal(err)
	}
	// A press under a message from before the pickup is about another one.
	stale := lastSeq(t, s, id, eventPickup) - 1
	if err := s.CantMakePickup(ctx, admin, id, PickupVia{Seq: stale}, now); !errors.Is(err, ErrNoPickup) {
		t.Fatalf("an old message's press: %v", err)
	}
	if err := s.CantMakePickup(ctx, newAccount(t, s, "ander@voorbeeld.nl", "old password 123", i18n.NL), id, PickupVia{}, now); !errors.Is(err, ErrNegotiationNotFound) {
		t.Fatalf("another account: %v", err)
	}
	if err := s.CantMakePickup(ctx, admin, id, PickupVia{Seq: lastSeq(t, s, id, eventPickup)}, now); err != nil {
		t.Fatal(err)
	}
	detail, err := s.NegotiationDetail(ctx, admin, id, now)
	if err != nil {
		t.Fatal(err)
	}
	if detail.State != (buyer.PickupPlanned) || detail.Pickup != nil {
		t.Fatalf("can't make it: %s %+v", detail.State, detail.Pickup)
	}
	if kinds := eventKinds(t, s, id); kinds[len(kinds)-1] != eventPickupCleared {
		t.Fatalf("events: %v", kinds)
	}
	var due bool
	if err := s.DB.QueryRow(ctx, `SELECT wake_at <= $2 FROM negotiations WHERE id = $1`, id, now).Scan(&due); err != nil || !due {
		t.Fatalf("the agent isn't woken to plan again: %v %v", due, err)
	}
	// Planned again, then picked up: done.
	if err := pickupStep(t, s, id, now, func() buyer.Step { p := planned(now.Add(48 * time.Hour)); p.To = ""; return p }()); err != nil {
		t.Fatal(err)
	}
	if err := s.PickupDone(ctx, admin, id, PickupVia{}, now); err != nil {
		t.Fatal(err)
	}
	if state := negotiationState(t, s, id); state != string(buyer.Done) {
		t.Fatalf("picked up: %s", state)
	}
	if err := s.PickupDone(ctx, admin, id, PickupVia{}, now); !errors.Is(err, ErrNegotiationNotAllowed) {
		t.Fatalf("done twice: %v", err)
	}

	// Didn't work out: paused, and "Gelukt?" isn't asked again.
	other := agreedNegotiation(t, s, admin, watch, "m83", now)
	if err := pickupStep(t, s, other, now, planned(now.Add(3*time.Hour))); err != nil {
		t.Fatal(err)
	}
	if err := s.PickupFailed(ctx, admin, other, PickupVia{}, now); err != nil {
		t.Fatal(err)
	}
	var paused bool
	if err := s.DB.QueryRow(ctx, `SELECT paused_at IS NOT NULL FROM negotiations WHERE id = $1`, other).Scan(&paused); err != nil || !paused {
		t.Fatalf("not paused: %v %v", paused, err)
	}
	if n, err := s.PickupMessages(ctx, now.Add(10*24*time.Hour)); err != nil || n != 0 {
		t.Fatalf("asked again after Niet gelukt: %d %v", n, err)
	}
}

func TestPickupMessages(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := agreedNegotiation(t, s, admin, watch, "m84", now)
	at := now.Add(5 * time.Hour)
	if err := pickupStep(t, s, id, now, planned(at)); err != nil {
		t.Fatal(err)
	}
	count := func(kind string) int {
		return countRows(t, s, `SELECT count(*) FROM negotiation_events WHERE negotiation_id = $1 AND kind = $2`, id, kind)
	}
	run := func(at time.Time, want int) {
		t.Helper()
		if n, err := s.PickupMessages(ctx, at); err != nil || n != want {
			t.Fatalf("PickupMessages at %v: %d %v, want %d", at.Sub(now), n, err, want)
		}
	}
	run(at.Add(-buyer.PickupReminderBefore-time.Minute), 0)
	// A pause doesn't hold the reminder up.
	if err := s.PauseNegotiation(ctx, admin, id, now); err != nil {
		t.Fatal(err)
	}
	run(at.Add(-buyer.PickupReminderBefore), 1)
	run(at.Add(-time.Minute), 0)
	if count(eventPickupReminder) != 1 {
		t.Fatal("reminded twice")
	}
	run(at.Add(buyer.PickupCheckAfter-time.Minute), 0)
	first := at.Add(buyer.PickupCheckAfter)
	run(first, 1)
	run(first.Add(time.Hour), 0)
	run(first.Add(buyer.PickupCheckAgain), 1)
	run(first.Add(10*buyer.PickupCheckAgain), 0)
	if count(eventPickupCheck) != buyer.PickupChecks {
		t.Fatalf("Gelukt? asked %d times", count(eventPickupCheck))
	}
	// A moved pickup is reminded again.
	if err := s.ResumeNegotiation(ctx, admin, id, now); err != nil {
		t.Fatal(err)
	}
	moved := planned(first.Add(10 * buyer.PickupCheckAgain).Add(3 * time.Hour))
	moved.To = ""
	if err := pickupStep(t, s, id, now, moved); err != nil {
		t.Fatal(err)
	}
	run(moved.Pickup.At.Add(-time.Hour), 1)
	if count(eventPickupReminder) != 2 {
		t.Fatal("the moved pickup wasn't reminded")
	}
}

func TestPickupRetention(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := agreedNegotiation(t, s, admin, watch, "m85", now)
	if err := pickupStep(t, s, id, now, planned(now.Add(3*time.Hour))); err != nil {
		t.Fatal(err)
	}
	place := func() (string, string) {
		var p, n string
		if err := s.DB.QueryRow(ctx, `SELECT pickup_place, pickup_seller_name FROM negotiations WHERE id = $1`, id).Scan(&p, &n); err != nil {
			t.Fatal(err)
		}
		return p, n
	}
	if pruned, err := s.PruneNegotiations(ctx, now.Add(3*time.Hour+buyer.PickupPlaceRetention-time.Minute)); err != nil || pruned.Places != 0 {
		t.Fatalf("blanked too soon: %+v %v", pruned, err)
	}
	if p, _ := place(); p == "" {
		t.Fatal("the place went too soon")
	}
	if pruned, err := s.PruneNegotiations(ctx, now.Add(3*time.Hour+buyer.PickupPlaceRetention+time.Minute)); err != nil || pruned.Places != 1 {
		t.Fatalf("not blanked: %+v %v", pruned, err)
	}
	if p, n := place(); p != "" || n != "" {
		t.Fatalf("left: %q %q", p, n)
	}
	if buyer.PickupPlaceRetention != 7*24*time.Hour {
		t.Fatal("the pickup place's retention changed: change docs/BUYER.md and the privacy text with it")
	}
}

// A yes to a held pickup that comes too late doesn't plan it.
func TestPickupTooSoon(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	id := agreedNegotiation(t, s, admin, watch, "m86", now)
	if err := pickupStep(t, s, id, now, planned(now.Add(time.Hour))); !errors.Is(err, ErrNegotiationNotAllowed) {
		t.Fatalf("a pickup within the hour: %v", err)
	}
}

// A question in pickup_planned holds up neither the reminder nor the user's
// answers; Gelukt closes it.
func TestPickupWhileAsking(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := agreedNegotiation(t, s, admin, watch, "m87", now)
	at := now.Add(5 * time.Hour)
	if err := pickupStep(t, s, id, now, planned(at)); err != nil {
		t.Fatal(err)
	}
	dueOnly(t, s, id, now)
	c := mustClaim(t, s, "agent", now)
	held := planned(at.Add(48 * time.Hour))
	held.To, held.SeenSeq = "", c.EventSeq
	if _, err := s.Ask(ctx, c.ID, c.ClaimID, buyer.Question{Kind: buyer.AboutSomeElse, Note: "Later?", Step: held, ExpiresAt: now.Add(time.Hour)}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ReleaseNegotiation(ctx, c.ID, c.ClaimID, nil, now); err != nil {
		t.Fatal(err)
	}
	if state := negotiationState(t, s, id); state != string(buyer.WaitingForYou) {
		t.Fatalf("state %s", state)
	}
	if n, err := s.PickupMessages(ctx, at.Add(-time.Hour)); err != nil || n != 1 {
		t.Fatalf("no reminder while asking: %d %v", n, err)
	}
	if err := s.PickupDone(ctx, admin, id, PickupVia{}, at.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if state := negotiationState(t, s, id); state != string(buyer.Done) {
		t.Fatalf("state %s", state)
	}
	if n := countRows(t, s, `SELECT count(*) FROM approvals WHERE negotiation_id = $1 AND status = 'open'`, id); n != 0 {
		t.Fatal("the question stayed open")
	}
	// Its held pickup keeps its time only, a week after.
	if _, err := s.PruneNegotiations(ctx, at.Add(48*time.Hour+buyer.PickupPlaceRetention+time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM approvals WHERE negotiation_id = $1 AND step::text LIKE '%Dorpsstraat%'`, id); n != 0 {
		t.Fatal("the held pickup's place is kept")
	}
	if n := countRows(t, s, `SELECT count(*) FROM approvals WHERE negotiation_id = $1 AND step->'pickup' ? 'at'`, id); n != 1 {
		t.Fatal("the held pickup's time went")
	}
}

// #4 of the final review: a pickup whose confirmation never reached the
// seller is dropped, and the agent plans again.
func TestPickupConfirmationFails(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := agreedNegotiation(t, s, admin, watch, "m88", now)
	if err := pickupStep(t, s, id, now, planned(now.Add(24*time.Hour))); err != nil {
		t.Fatal(err)
	}
	sendNext(t, s, now, ActionResult{Error: "logged out"})
	detail, err := s.NegotiationDetail(ctx, admin, id, now)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Pickup != nil || detail.State != buyer.PickupPlanned {
		t.Fatalf("after the failed confirmation: %s %+v", detail.State, detail.Pickup)
	}
	if kinds := eventKinds(t, s, id); kinds[len(kinds)-1] != eventPickupCleared {
		t.Fatalf("events %v", kinds)
	}
	// A later message that fails leaves a pickup planned since alone.
	if err := pickupStep(t, s, id, now, func() buyer.Step { p := planned(now.Add(30 * time.Hour)); p.To = ""; return p }()); err != nil {
		t.Fatal(err)
	}
	sendNext(t, s, now, ActionResult{Sent: true, ExternalID: "ok-88"})
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "Tot dan"})
	sendNext(t, s, now, ActionResult{Error: "logged out"})
	if detail, _ = s.NegotiationDetail(ctx, admin, id, now); detail.Pickup == nil {
		t.Fatal("a later failed message dropped the pickup")
	}
}

// askPickup holds step in a question on id, open until expires.
func askPickup(t *testing.T, s *Store, id string, now, expires time.Time, step buyer.Step) Approval {
	t.Helper()
	dueOnly(t, s, id, now)
	c := mustClaim(t, s, "agent", now)
	step.SeenSeq = c.EventSeq
	a, err := s.Ask(t.Context(), c.ID, c.ClaimID, buyer.Question{Kind: buyer.AboutSomeElse, Note: "Ophalen?", Step: step, ExpiresAt: expires}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReleaseNegotiation(t.Context(), c.ID, c.ClaimID, nil, now); err != nil {
		t.Fatal(err)
	}
	return a
}

func distanceOK(t *testing.T, s *Store, id string) bool {
	t.Helper()
	var ok bool
	if err := s.DB.QueryRow(t.Context(), `SELECT pickup_distance_ok FROM negotiations WHERE id = $1`, id).Scan(&ok); err != nil {
		t.Fatal(err)
	}
	return ok
}

// #8 of the final review: a yes to a pickup held for its time only doesn't
// count as a yes to its distance; one held for its distance does.
func TestPickupDistanceYes(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	for _, asked := range []bool{false, true} {
		item := map[bool]string{false: "m91", true: "m92"}[asked]
		onSale(t, s, watch, admin, item, now)
		id := agreedNegotiation(t, s, admin, watch, item, now)
		held := planned(now.Add(24 * time.Hour))
		held.Pickup.DistanceAsked = asked
		a := askPickup(t, s, id, now, now.Add(time.Hour), held)
		if _, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: a.ID, Account: admin, Answer: buyer.Yes, Via: buyer.Dashboard}, now); err != nil {
			t.Fatal(err)
		}
		if negotiationState(t, s, id) != string(buyer.PickupPlanned) || distanceOK(t, s, id) != asked {
			t.Fatalf("asked about the distance %t: %s %t", asked, negotiationState(t, s, id), distanceOK(t, s, id))
		}
	}
}

// #12 of the final review: a dry run gets no reminder or "Gelukt?".
func TestNoPickupMessagesInADryRun(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	id := agreedNegotiation(t, s, admin, watch, "m95", now)
	at := now.Add(5 * time.Hour)
	if err := pickupStep(t, s, id, now, planned(at)); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `UPDATE negotiations SET dry_run = true WHERE id = $1`, id)
	for _, when := range []time.Time{at.Add(-time.Hour), at.Add(3 * time.Hour), at.Add(48 * time.Hour)} {
		if n, err := s.PickupMessages(t.Context(), when); err != nil || n != 0 {
			t.Fatalf("a dry run at %s: %d %v", when, n, err)
		}
	}
}

// #14 of the final review: the same pickup confirmed again keeps its
// reminder, and the buttons under it; a moved one starts again.
func TestPickupConfirmedAgain(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := agreedNegotiation(t, s, admin, watch, "m96", now)
	at := now.Add(5 * time.Hour)
	if err := pickupStep(t, s, id, now, planned(at)); err != nil {
		t.Fatal(err)
	}
	if n, err := s.PickupMessages(ctx, at.Add(-time.Hour)); err != nil || n != 1 {
		t.Fatalf("reminder: %d %v", n, err)
	}
	seq := lastSeq(t, s, id, eventPickup)
	again := planned(at)
	again.To = ""
	if err := pickupStep(t, s, id, now, again); err != nil {
		t.Fatal(err)
	}
	if n, err := s.PickupMessages(ctx, at.Add(-time.Hour)); err != nil || n != 0 || lastSeq(t, s, id, eventPickup) != seq {
		t.Fatalf("the same pickup again: %d %v, pickup event %d after %d", n, err, lastSeq(t, s, id, eventPickup), seq)
	}
	moved := planned(at.Add(time.Hour))
	moved.To = ""
	if err := pickupStep(t, s, id, now, moved); err != nil {
		t.Fatal(err)
	}
	if n, err := s.PickupMessages(ctx, at.Add(-time.Hour)); err != nil || n != 1 {
		t.Fatalf("a moved pickup's reminder: %d %v", n, err)
	}
}

// #13 of the final review: a held pickup's place goes with the others, also
// while its question was never closed.
func TestOpenHeldPickupRetention(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	id := agreedNegotiation(t, s, admin, watch, "m97", now)
	at := now.Add(24 * time.Hour)
	askPickup(t, s, id, now, now.Add(time.Hour), planned(at))
	if _, err := s.PruneNegotiations(t.Context(), at.Add(buyer.PickupPlaceRetention+time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM approvals WHERE negotiation_id = $1 AND step::text LIKE '%Dorpsstraat%'`, id); n != 0 {
		t.Fatal("an open held pickup keeps its place")
	}
}

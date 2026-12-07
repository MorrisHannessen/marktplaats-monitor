package store

import (
	"errors"
	"testing"
	"time"

	"marktplaats-monitor/internal/buyer"
)

const sendKey = "00000000-0000-4000-8000-000000000001"

func TestSendAsUser(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	msg := UserSend{Kind: buyer.SendMessage, Text: "Is hij er nog?", Key: sendKey}

	if err := s.SendAsUser(ctx, admin, id, msg, now); !errors.Is(err, ErrNegotiationNotYours) {
		t.Fatalf("while the AI drives: %v", err)
	}
	if err := s.TakeOverNegotiation(ctx, admin, id, now); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []UserSend{
		{Kind: buyer.SendMessage, Text: "  ", Key: sendKey},
		{Kind: buyer.SendMessage, Text: "hoi", Key: "nope"},
		{Kind: buyer.SendBid, AmountCents: 0, Key: sendKey},
		{Kind: buyer.SendBid, AmountCents: buyer.MaxCents + 1, Key: sendKey},
		{Kind: buyer.SendWithdrawBid, Key: sendKey},
	} {
		if err := s.SendAsUser(ctx, admin, id, bad, now); !errors.Is(err, ErrNegotiationSend) {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
	// A retry with the same key queues it once.
	for range 2 {
		if err := s.SendAsUser(ctx, admin, id, msg, now); err != nil {
			t.Fatal(err)
		}
	}
	bid := UserSend{Kind: buyer.SendBid, AmountCents: 26500, Key: "00000000-0000-4000-8000-000000000002"}
	if err := s.SendAsUser(ctx, admin, id, bid, now); err != nil {
		t.Fatal(err)
	}
	// The same key in another negotiation is another send.
	other := startNegotiation(t, s, newNegotiation(admin, watch, "m9"), now)
	if err := s.TakeOverNegotiation(ctx, admin, other, now); err != nil {
		t.Fatal(err)
	}
	if err := s.SendAsUser(ctx, admin, other, msg, now); err != nil {
		t.Fatal(err)
	}
	if d, err := s.NegotiationDetail(ctx, admin, other, now); err != nil || len(d.Actions) != 1 {
		t.Fatalf("the same key elsewhere: %+v %v", d.Actions, err)
	}
	d, err := s.NegotiationDetail(ctx, admin, id, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Actions) != 2 || d.Actions[0].MadeBy != byUser || d.Actions[0].Text != msg.Text || d.Actions[1].AmountCents == nil || *d.Actions[1].AmountCents != 26500 {
		t.Fatalf("actions: %+v", d.Actions)
	}

	if err := s.PauseNegotiation(ctx, admin, id, now); err != nil {
		t.Fatal(err)
	}
	bid.Key = "00000000-0000-4000-8000-000000000003"
	if err := s.SendAsUser(ctx, admin, id, bid, now); !errors.Is(err, ErrNegotiationPaused) {
		t.Fatalf("while paused: %v", err)
	}
	if err := s.CancelNegotiation(ctx, admin, id, now); err != nil {
		t.Fatal(err)
	}
	if err := s.SendAsUser(ctx, admin, id, bid, now); !errors.Is(err, ErrNegotiationNotAllowed) {
		t.Fatalf("after the end: %v", err)
	}
	stranger, err := s.CreateAccount("ander@voorbeeld.nl", "long enough password", "nl")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SendAsUser(ctx, stranger, id, msg, now); !errors.Is(err, ErrBuyerOff) && !errors.Is(err, ErrNegotiationNotFound) {
		t.Fatalf("someone else's: %v", err)
	}
}

func TestSetStateAsUser(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)

	if err := s.SetStateAsUser(ctx, admin, id, buyer.Agreed, 25000, now); !errors.Is(err, ErrNegotiationNotYours) {
		t.Fatalf("while the AI drives: %v", err)
	}
	if err := s.TakeOverNegotiation(ctx, admin, id, now); err != nil {
		t.Fatal(err)
	}
	for _, to := range []buyer.State{buyer.Cancelled, buyer.Stopped, buyer.Negotiating, "nope"} {
		if err := s.SetStateAsUser(ctx, admin, id, to, 0, now); !errors.Is(err, ErrNegotiationState) {
			t.Fatalf("to %s: %v", to, err)
		}
	}
	// Agreed needs the price; from found it goes through contacted and
	// negotiating.
	if err := s.SetStateAsUser(ctx, admin, id, buyer.Agreed, 0, now); !errors.Is(err, ErrNegotiationState) {
		t.Fatalf("without a price: %v", err)
	}
	if err := s.SetStateAsUser(ctx, admin, id, buyer.Agreed, 25000, now); err != nil {
		t.Fatal(err)
	}
	d, err := s.NegotiationDetail(ctx, admin, id, now)
	if err != nil {
		t.Fatal(err)
	}
	if d.State != buyer.Agreed || d.AgreedCents == nil || *d.AgreedCents != 25000 {
		t.Fatalf("agreed: %s %v", d.State, d.AgreedCents)
	}
	// A wrong price is corrected with agreed again; a price on a way that
	// doesn't pass agreed is refused, not dropped.
	if err := s.SetStateAsUser(ctx, admin, id, buyer.Agreed, 24000, now); err != nil {
		t.Fatal(err)
	}
	if d, err = s.NegotiationDetail(ctx, admin, id, now); err != nil || d.AgreedCents == nil || *d.AgreedCents != 24000 || d.LastEvent.Reason != ReasonPriceChanged {
		t.Fatalf("corrected: %v %+v %v", d.AgreedCents, d.LastEvent, err)
	}
	if err := s.SetStateAsUser(ctx, admin, id, buyer.Done, 23000, now); !errors.Is(err, ErrNegotiationState) {
		t.Fatalf("a price with done: %v", err)
	}
	// The price stays; done goes through pickup planned.
	if err := s.SetStateAsUser(ctx, admin, id, buyer.Done, 0, now); err != nil {
		t.Fatal(err)
	}
	if got := negotiationState(t, s, id); got != string(buyer.Done) {
		t.Fatalf("state %s", got)
	}
	if err := s.SetStateAsUser(ctx, admin, id, buyer.Lost, 0, now); !errors.Is(err, ErrNegotiationNotAllowed) {
		t.Fatalf("after the end: %v", err)
	}

	lost := startNegotiation(t, s, newNegotiation(admin, watch, "m2"), now)
	if err := s.TakeOverNegotiation(ctx, admin, lost, now); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStateAsUser(ctx, admin, lost, buyer.Paid, 0, now); !errors.Is(err, ErrNegotiationState) {
		t.Fatalf("paid without a price: %v", err)
	}
	if err := s.SetStateAsUser(ctx, admin, lost, buyer.Lost, 0, now); err != nil {
		t.Fatal(err)
	}
}

func TestWaitingViewAndUsualPrice(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	in := newNegotiation(admin, watch, "m1")
	in.UsualCents = ptr(int64(28000))
	asked := startNegotiation(t, s, in, now)
	quiet := startNegotiation(t, s, newNegotiation(admin, watch, "m2"), now)
	askPrice(t, s, asked, now, 27000)

	waiting, err := s.Negotiations(ctx, admin, ViewWaiting, "", now)
	if err != nil || len(waiting.Items) != 1 || waiting.Items[0].ID != asked || waiting.Items[0].Question == nil {
		t.Fatalf("waiting: %+v %v", waiting, err)
	}
	if u := waiting.Items[0].UsualCents; u == nil || *u != 28000 {
		t.Fatalf("usual price: %v", u)
	}
	d, err := s.NegotiationDetail(ctx, admin, quiet, now)
	if err != nil || d.UsualCents != nil {
		t.Fatalf("without a median: %v %v", d.UsualCents, err)
	}
	in = newNegotiation(admin, watch, "m3")
	in.UsualCents = ptr(int64(-1))
	if _, _, err := s.StartNegotiation(ctx, in, now); !errors.Is(err, ErrNegotiationListing) {
		t.Fatalf("a negative usual price: %v", err)
	}
}

// Final review (#80): a user's send starts the idle periods again; a state
// needs the buyer and no pause, except lost; it moves in one step; and the
// waiting view leaves out an expired question.
func TestUserActsFinalReview(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	if err := s.TakeOverNegotiation(ctx, admin, id, now); err != nil {
		t.Fatal(err)
	}
	old := now.Add(-40 * 24 * time.Hour)
	execSQL(t, s, `UPDATE negotiations SET last_event_at = $2 WHERE id = $1`, id, old)
	if err := s.SendAsUser(ctx, admin, id, UserSend{Kind: buyer.SendMessage, Text: "Nog te koop?", Key: sendKey}, now); err != nil {
		t.Fatal(err)
	}
	var last time.Time
	if err := s.DB.QueryRow(ctx, `SELECT last_event_at FROM negotiations WHERE id = $1`, id).Scan(&last); err != nil || !last.Equal(now) {
		t.Fatalf("last_event_at %v, want %v (%v)", last, now, err)
	}

	// One step from found to agreed: no contacted or negotiating that didn't happen.
	before := len(eventKinds(t, s, id))
	if err := s.SetStateAsUser(ctx, admin, id, buyer.Agreed, 25000, now); err != nil {
		t.Fatal(err)
	}
	if kinds := eventKinds(t, s, id); len(kinds) != before+1 || kinds[len(kinds)-1] != eventState {
		t.Fatalf("events after agreed: %v", kinds[before:])
	}
	// Done straight from agreed, without a pickup that wasn't planned.
	paused := startNegotiation(t, s, newNegotiation(admin, watch, "m2"), now)
	if err := s.TakeOverNegotiation(ctx, admin, paused, now); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStateAsUser(ctx, admin, id, buyer.Done, 0, now); err != nil {
		t.Fatal(err)
	}
	if kinds := eventKinds(t, s, id); len(kinds) != before+2 {
		t.Fatalf("events after done: %v", kinds[before:])
	}

	// Paused: only lost.
	if err := s.PauseNegotiation(ctx, admin, paused, now); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStateAsUser(ctx, admin, paused, buyer.Agreed, 25000, now); !errors.Is(err, ErrNegotiationPaused) {
		t.Fatalf("agreed while paused: %v", err)
	}
	// No longer allowed the buyer: only lost.
	execSQL(t, s, `UPDATE users SET role = 'user' WHERE id = $1`, admin)
	if err := s.ResumeNegotiation(ctx, admin, paused, now); !errors.Is(err, ErrBuyerOff) {
		t.Fatalf("resume for a normal account: %v", err)
	}
	if err := s.SetStateAsUser(ctx, admin, paused, buyer.Agreed, 25000, now); !errors.Is(err, ErrBuyerOff) {
		t.Fatalf("agreed for a normal account: %v", err)
	}
	if err := s.SetStateAsUser(ctx, admin, paused, buyer.Lost, 0, now); err != nil {
		t.Fatalf("lost while paused, for a normal account: %v", err)
	}
	execSQL(t, s, `UPDATE users SET role = 'admin' WHERE id = $1`, admin)

	// The waiting view: an expired question isn't waiting any more.
	asked := startNegotiation(t, s, newNegotiation(admin, watch, "m3"), now)
	askPrice(t, s, asked, now, 27000)
	later := now.Add(2 * time.Hour)
	if list, err := s.Negotiations(ctx, admin, ViewWaiting, "", later); err != nil || len(list.Items) != 0 {
		t.Fatalf("waiting after the question expired: %+v %v", list.Items, err)
	}
	if list, err := s.Negotiations(ctx, admin, ViewWaiting, "", now); err != nil || len(list.Items) != 1 {
		t.Fatalf("waiting before: %+v %v", list.Items, err)
	}
}

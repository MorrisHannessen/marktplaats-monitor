package sender

import (
	"context"
	"testing"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/buyer/fakemp"
	"marktplaats-monitor/internal/marktplaats/session"
	"marktplaats-monitor/internal/store"
)

// The fake seller (#84) is a Market.
var _ Market = (*fakemp.User)(nil)

// lastOf is the ID the fake gave the last thing of kind it received.
func lastOf(f *fakemp.Market, kind buyer.SendKind) string {
	id := ""
	for _, r := range f.Received() {
		if r.Kind == kind {
			id = r.ID
		}
	}
	return id
}

// sentOf counts what of kind reached the fake seller.
func sentOf(f *fakemp.Market, kind buyer.SendKind) int {
	n := 0
	for _, r := range f.Received() {
		if r.Kind == kind {
			n++
		}
	}
	return n
}

// #75's sender and inbox reader against W5's fake seller: a chat, a reply,
// lost answers that never lead to a second send, a bid found by the
// account's own ID, taking it back, and a logout that stops the account.
func TestAgainstTheFakeSeller(t *testing.T) {
	w := newWorld(t)
	f := fakemp.New(func() time.Time { return w.now })
	f.AddListing(fakemp.Listing{ItemID: "m1", Title: "PS5", PriceType: "MIN_BID", AskingCents: 30000, MinBidCents: 20000})
	f.OnReceive(func(r fakemp.Received) {
		if r.Kind == buyer.SendMessage && r.Text == "Hoi, is hij er nog?" {
			f.SellerWrites("m1", "Ja, hij is er nog")
		}
	})
	user := f.AsUser()
	w.s.Markets = func(context.Context, string) (Market, error) { return user, nil }
	w.st.sessions["a"] = store.MarktplaatsSession{Status: store.SessionOK, UserID: fakemp.Us, Version: 1}

	// The first message starts the chat; the seller answers; the reader reads it.
	a := w.st.queue("a", "n1", "m1", buyer.SendMessage, "Hoi, is hij er nog?", 0)
	w.step()
	if !a.result.Sent || a.result.ExternalID != lastOf(f, buyer.SendMessage) || w.st.convs["n1"] != "c-m1" || sentOf(f, buyer.SendMessage) != 1 {
		t.Fatalf("first message: %+v %q %d", a.result, w.st.convs["n1"], sentOf(f, buyer.SendMessage))
	}
	chats := &chatStore{fakeStore: w.st, chats: []store.ChatToRead{{NegotiationID: "n1", Account: "a", ItemID: "m1", OwnUserID: fakemp.Us}}}
	r := &Reader{Store: chats, Markets: w.s.Markets, Now: func() time.Time { return w.now }}
	ReaderDefaults(r)
	if err := r.Round(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := w.st.incoming["n1"]; len(got) != 1 || got[0].Text != "Ja, hij is er nog" {
		t.Fatalf("the seller's answer: %+v", got)
	}

	// Delivered, then the answer is lost: read back as sent, not sent again.
	user.LoseNext(fakemp.ChangeMessage, true)
	b := w.st.queue("a", "n1", "m1", buyer.SendMessage, "Ik bied 250", 0)
	w.step()
	if !b.result.Sent || b.result.ExternalID != lastOf(f, buyer.SendMessage) {
		t.Fatalf("read back: %+v", b.result)
	}
	// Lost before it arrived: sent once more on the next claim.
	user.LoseNext(fakemp.ChangeMessage, false)
	c := w.st.queue("a", "n1", "m1", buyer.SendMessage, "Nog iets", 0)
	w.step()
	if c.status != "sending" || sentOf(f, buyer.SendMessage) != 2 {
		t.Fatalf("not there, not sent again within the lease: %q %d", c.status, sentOf(f, buyer.SendMessage))
	}
	w.now = w.now.Add(Defaults.Lease)
	w.step()
	if !c.result.Sent || sentOf(f, buyer.SendMessage) != 3 {
		t.Fatalf("once more: %+v, %d messages reached the seller", c.result, sentOf(f, buyer.SendMessage))
	}

	// A bid whose answer is lost is found by the account's own ID.
	user.LoseNext(fakemp.ChangeBid, true)
	d := w.st.queue("a", "n1", "m1", buyer.SendBid, "", 25000)
	w.step()
	if !d.result.Sent || d.result.ExternalID != lastOf(f, buyer.SendBid) || sentOf(f, buyer.SendBid) != 1 {
		t.Fatalf("bid: %+v", d.result)
	}
	e := w.st.queue("a", "n1", "m1", buyer.SendWithdrawBid, "", 0)
	w.step()
	if l, err := f.Listing("m1"); !e.result.Sent || err != nil || l.OurBidCents != 0 {
		t.Fatalf("taken back: %+v %+v %v", e.result, l, err)
	}

	// Logged out: the account stops, and nothing reaches the seller.
	before := len(f.Received())
	f.FailNext(fakemp.ErrLoggedOut)
	g := w.st.queue("a", "n1", "m1", buyer.SendMessage, "Hallo?", 0)
	w.step()
	if w.st.sessions["a"].Status != store.SessionNeedsLogin || g.status != "pending" || len(f.Received()) != before {
		t.Errorf("stopped: %q %q %d", w.st.sessions["a"].Status, g.status, len(f.Received())-before)
	}
}

// The lost answers and stops left: a first message, a bid lost before it
// arrived next to another buyer's at its amount, a withdrawal lost after and
// before it arrived, rude language, an outbid, and the reader's stop.
func TestLostAnswersAndStopsAgainstTheFakeSeller(t *testing.T) {
	w := newWorld(t)
	f := fakemp.New(func() time.Time { return w.now })
	f.AddListing(fakemp.Listing{ItemID: "m1", PriceType: "MIN_BID", AskingCents: 30000, MinBidCents: 20000})
	user := f.AsUser()
	// A Market per call, as Markets makes them: the losses are the fake's.
	w.s.Markets = func(context.Context, string) (Market, error) { return f.AsUser(), nil }
	w.st.sessions["a"] = store.MarktplaatsSession{Status: store.SessionOK, UserID: fakemp.Us, Version: 1}

	// The first message arrives, its answer doesn't: read back from the new chat.
	user.LoseNext(fakemp.ChangeMessage, true)
	a := w.st.queue("a", "n1", "m1", buyer.SendMessage, "Hoi", 0)
	w.step()
	if !a.result.Sent || a.result.ExternalID != lastOf(f, buyer.SendMessage) || sentOf(f, buyer.SendMessage) != 1 {
		t.Fatalf("a lost first answer: %+v", a.result)
	}
	// A bid that never arrived, with another buyer's at its amount: it ends
	// unsure on its first claim, not taken for the other's, not placed.
	f.OtherBids("m1", 25000)
	user.LoseNext(fakemp.ChangeBid, false)
	b := w.st.queue("a", "n1", "m1", buyer.SendBid, "", 25000)
	w.step()
	if b.status != "done" || b.result.Sent || b.result.Error != "unsure" || sentOf(f, buyer.SendBid) != 0 {
		t.Fatalf("a bid lost before it arrived: %q %+v %d", b.status, b.result, sentOf(f, buyer.SendBid))
	}
	// Two bids, one withdrawal whose answer is lost after it arrived: read
	// back, both gone.
	for _, cents := range []int64{26000, 27000} {
		c := w.st.queue("a", "n1", "m1", buyer.SendBid, "", cents)
		w.step()
		if !c.result.Sent {
			t.Fatalf("bid %d: %+v", cents, c.result)
		}
	}
	user.LoseNext(fakemp.ChangeWithdraw, true)
	d := w.st.queue("a", "n1", "m1", buyer.SendWithdrawBid, "", 0)
	w.step()
	if l, _ := f.Listing("m1"); !d.result.Sent || l.OurBidCents != 0 || sentOf(f, buyer.SendWithdrawBid) != 2 {
		t.Fatalf("a withdrawal lost after it arrived: %+v %+v", d.result, l)
	}
	// One lost before it arrived: the read shows the bid still there, unsure.
	g := w.st.queue("a", "n1", "m1", buyer.SendBid, "", 28000)
	w.step()
	user.LoseNext(fakemp.ChangeWithdraw, false)
	h := w.st.queue("a", "n1", "m1", buyer.SendWithdrawBid, "", 0)
	w.step()
	if l, _ := f.Listing("m1"); !g.result.Sent || h.result.Error != "unsure" || l.OurBidCents != 28000 || sentOf(f, buyer.SendWithdrawBid) != 2 {
		t.Fatalf("a withdrawal lost before it arrived: %+v %+v", h.result, l)
	}
	// Rude language, as the client says it, is held back.
	f.FailNext(session.ErrRude)
	e := w.st.queue("a", "n1", "m1", buyer.SendMessage, "...", 0)
	w.step()
	if e.result.Error != "held_rude" {
		t.Fatalf("rude: %+v", e.result)
	}
	// The reader watches the bid: highest, then outbid by another buyer.
	chats := &chatStore{fakeStore: w.st, chats: []store.ChatToRead{{NegotiationID: "n1", Account: "a", ItemID: "m1", OwnUserID: fakemp.Us, HasBid: true}}}
	r := &Reader{Store: chats, Markets: w.s.Markets, Now: func() time.Time { return w.now }}
	ReaderDefaults(r)
	ctx := context.Background()
	outbid := bidChangesTotal.snapshot()["outbid"]
	if err := r.Round(ctx); err != nil {
		t.Fatal(err)
	}
	f.OtherBids("m1", 30000)
	w.now = w.now.Add(r.BidsEvery + r.Quiet)
	if err := r.Round(ctx); err != nil {
		t.Fatal(err)
	}
	if got := bidChangesTotal.snapshot()["outbid"]; got != outbid+1 {
		t.Errorf("outbid counted %d times", got-outbid)
	}
	// The reader is rate limited: the account stops.
	w.now = w.now.Add(r.Quiet)
	user.FailNextRead(session.ErrRateLimited)
	if err := r.Round(ctx); err != nil {
		t.Fatal(err)
	}
	if w.st.sessions["a"].Status != store.SessionRateLimited {
		t.Errorf("the reader's stop: %q", w.st.sessions["a"].Status)
	}
}

package fakemp

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/buyer/agent"
	"marktplaats-monitor/internal/marktplaats/session"
)

// The fake's errors come out as the client's, and taking a bid back twice
// is done, as the sender expects.
func TestUserSpeaksTheClientsErrors(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	m := New(func() time.Time { return now })
	m.AddListing(Listing{ItemID: "m1", PriceType: "MIN_BID", AskingCents: 30000, MinBidCents: 20000})
	m.AddListing(Listing{ItemID: "fixed", PriceType: "FIXED", AskingCents: 30000})
	u := m.AsUser()
	ctx := context.Background()
	if err := u.PlaceBid(ctx, "m1", 100); !errors.Is(err, session.ErrRefused) {
		t.Errorf("too low: %v", err)
	}
	if err := u.PlaceBid(ctx, "fixed", 25000); !errors.Is(err, session.ErrRefused) {
		t.Errorf("no bids: %v", err)
	}
	m.FailNext(ErrRateLimited)
	if err := u.StartChat(ctx, "m1", "Hoi"); !errors.Is(err, session.ErrRateLimited) {
		t.Errorf("rate limited: %v", err)
	}
	if err := u.PlaceBid(ctx, "m1", 21000); err != nil {
		t.Fatal(err)
	}
	if err := u.PlaceBid(ctx, "m1", 22000); err != nil {
		t.Fatal(err)
	}
	bids, err := u.Bids(ctx, "m1")
	if err != nil || len(bids.Bids) != 2 || bids.Bids[0].User.ID != Us || bids.MinimumCents != 22000+bidStep {
		t.Fatalf("bids %+v %v", bids, err)
	}
	for _, b := range bids.Bids {
		if err := u.DeleteBid(ctx, string(b.ID)); err != nil {
			t.Errorf("take back %s: %v", b.ID, err)
		}
	}
	if err := u.DeleteBid(ctx, "bid-x"); !errors.Is(err, session.ErrCantWithdraw) {
		t.Errorf("no such bid: %v", err)
	}
	if bids, _ := u.Bids(ctx, "m1"); len(bids.Bids) != 0 {
		t.Errorf("left %+v", bids.Bids)
	}
	// A chat per listing, the seller's messages counted as unread.
	if err := u.StartChat(ctx, "m1", "Hoi"); err != nil {
		t.Fatal(err)
	}
	m.SellerWrites("m1", "Ja")
	chats, _ := u.Conversations(ctx)
	if len(chats) != 1 || chats[0].ID != "c-m1" || chats[0].Unread != 1 || chats[0].LastMessage.SenderID != Seller {
		t.Fatalf("chats %+v", chats)
	}
	msgs, err := u.Messages(ctx, "c-m1")
	if err != nil || len(msgs) != 2 || msgs[0].SenderID != Us || msgs[1].Data.Text != "Ja" {
		t.Fatalf("messages %+v %v", msgs, err)
	}
	m.SetStatus("m1", agent.ListingSold)
	if _, err := u.Send(ctx, "c-m1", "Nog daar?"); !errors.Is(err, session.ErrRefused) {
		t.Errorf("sold: %v", err)
	}
}

// The client's own errors pass as they are; anything else is unclear for a
// change and a plain error for a read; LoseNext takes only known changes.
func TestUserPassesSessionErrors(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	m := New(func() time.Time { return now })
	m.AddListing(Listing{ItemID: "m1", PriceType: "MIN_BID", MinBidCents: 20000})
	u := m.AsUser()
	ctx := context.Background()
	for _, want := range []error{session.ErrBlocked, session.ErrChallenge, session.ErrRude} {
		m.FailNext(want)
		if err := u.StartChat(ctx, "m1", "Hoi"); !errors.Is(err, want) || errors.Is(err, session.ErrRefused) {
			t.Errorf("%v came out as %v", want, err)
		}
	}
	m.FailNext(errors.New("connection reset"))
	if err := u.PlaceBid(ctx, "m1", 25000); !errors.Is(err, session.ErrUnclear) {
		t.Errorf("a broken change: %v", err)
	}
	u.FailNextRead(errors.New("connection reset"))
	if _, err := u.Bids(ctx, "m1"); err == nil || errors.Is(err, session.ErrRefused) || errors.Is(err, session.ErrUnclear) {
		t.Errorf("a broken read: %v", err)
	}
	u.FailNextRead(session.ErrNeedsLogin)
	if _, err := u.Conversations(ctx); !errors.Is(err, session.ErrNeedsLogin) {
		t.Errorf("a read logged out: %v", err)
	}
	// A withdrawal sees a logout first, also for a bid already taken back.
	if err := u.PlaceBid(ctx, "m1", 25000); err != nil {
		t.Fatal(err)
	}
	bids, _ := u.Bids(ctx, "m1")
	id := string(bids.Bids[0].ID)
	if err := u.DeleteBid(ctx, id); err != nil {
		t.Fatal(err)
	}
	m.FailNext(ErrLoggedOut)
	if err := u.DeleteBid(ctx, id); !errors.Is(err, session.ErrNeedsLogin) {
		t.Errorf("a logout on a repeat: %v", err)
	}
	if err := u.DeleteBid(ctx, id); err != nil {
		t.Errorf("a repeat is done: %v", err)
	}
	defer func() {
		if recover() == nil {
			t.Error("an unknown change is taken")
		}
	}()
	u.LoseNext("bids", true)
}

// DeleteBid takes one bid back, as Marktplaats does, also with calls at once.
func TestDeleteBidTakesOneBack(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	m := New(func() time.Time { return now })
	m.AddListing(Listing{ItemID: "m1", PriceType: "MIN_BID", MinBidCents: 20000})
	u := m.AsUser()
	ctx := context.Background()
	for _, c := range []int64{21000, 22000} {
		if err := u.PlaceBid(ctx, "m1", c); err != nil {
			t.Fatal(err)
		}
	}
	bids, _ := u.Bids(ctx, "m1")
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Go(func() { errs[i] = u.DeleteBid(ctx, string(bids.Bids[0].ID)) })
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Errorf("at once: %v", err)
		}
	}
	left, _ := u.Bids(ctx, "m1")
	if len(left.Bids) != 1 || left.Bids[0].ID != bids.Bids[1].ID {
		t.Fatalf("left %+v", left.Bids)
	}
	withdrawals := 0
	for _, r := range m.Received() {
		if r.Kind == buyer.SendWithdrawBid {
			withdrawals++
		}
	}
	if withdrawals != 1 {
		t.Errorf("%d withdrawals received", withdrawals)
	}
}

// Lost answers are unclear whatever happened, for every change; one lost
// before it arrived reaches nothing and leaves a FailNext for the next.
func TestLostAnswersAreUnclear(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	m := New(func() time.Time { return now })
	m.AddListing(Listing{ItemID: "m1", PriceType: "MIN_BID", MinBidCents: 20000})
	u := m.AsUser()
	ctx := context.Background()
	m.LoseNext(ChangeMessage, true)
	if err := u.StartChat(ctx, "m1", "Hoi"); !errors.Is(err, session.ErrUnclear) || len(m.Messages("m1")) != 1 {
		t.Errorf("a first message: %v", err)
	}
	m.LoseNext(ChangeMessage, true)
	if _, err := u.Send(ctx, "c-m1", "Nog iets"); !errors.Is(err, session.ErrUnclear) || len(m.Messages("m1")) != 2 {
		t.Errorf("a message: %v", err)
	}
	m.LoseNext(ChangeBid, true)
	if err := u.PlaceBid(ctx, "m1", 100); !errors.Is(err, session.ErrUnclear) {
		t.Errorf("a refused bid whose answer is lost: %v", err)
	}
	m.LoseNext(ChangeBid, true)
	if err := u.PlaceBid(ctx, "m1", 25000); !errors.Is(err, session.ErrUnclear) {
		t.Errorf("a bid: %v", err)
	}
	bids, _ := u.Bids(ctx, "m1")
	m.LoseNext(ChangeWithdraw, true)
	if err := u.DeleteBid(ctx, string(bids.Bids[0].ID)); !errors.Is(err, session.ErrUnclear) {
		t.Errorf("a withdrawal: %v", err)
	}
	if left, _ := u.Bids(ctx, "m1"); len(left.Bids) != 0 {
		t.Errorf("delivered: %+v", left.Bids)
	}
	before := len(m.Received())
	m.FailNext(ErrLoggedOut)
	m.LoseNext(ChangeMessage, false)
	if _, err := u.Send(ctx, "c-m1", "Weg"); !errors.Is(err, session.ErrUnclear) || len(m.Received()) != before {
		t.Errorf("lost before it arrived: %v", err)
	}
	if _, err := u.Send(ctx, "c-m1", "Weer"); !errors.Is(err, session.ErrNeedsLogin) {
		t.Errorf("the FailNext waits for the next: %v", err)
	}
}

// A chat Marktplaats doesn't know is refused, to read and to send in.
func TestAnUnknownChatIsRefused(t *testing.T) {
	m := New(time.Now)
	m.AddListing(Listing{ItemID: "m1", PriceType: "FIXED"})
	u := m.AsUser()
	ctx := context.Background()
	for _, conv := range []string{"c-m1", "c-nothing", "other"} {
		if _, err := u.Messages(ctx, conv); !errors.Is(err, session.ErrRefused) {
			t.Errorf("read %s: %v", conv, err)
		}
		if _, err := u.Send(ctx, conv, "Hoi"); !errors.Is(err, session.ErrRefused) {
			t.Errorf("send in %s: %v", conv, err)
		}
	}
	if len(m.Received()) != 0 {
		t.Errorf("received %+v", m.Received())
	}
}

// Every refused withdrawal is ErrCantWithdraw; another buyer's bid stays;
// one taken back before is done, also once the listing sold.
func TestWithdrawalRefusals(t *testing.T) {
	m := New(time.Now)
	m.AddListing(Listing{ItemID: "m1", PriceType: "MIN_BID", MinBidCents: 20000})
	u := m.AsUser()
	ctx := context.Background()
	m.OtherBids("m1", 21000)
	if err := u.PlaceBid(ctx, "m1", 22000); err != nil {
		t.Fatal(err)
	}
	if err := u.PlaceBid(ctx, "m1", 23000); err != nil {
		t.Fatal(err)
	}
	bids, _ := u.Bids(ctx, "m1")
	theirs, first, second := string(bids.Bids[0].ID), string(bids.Bids[1].ID), string(bids.Bids[2].ID)
	if err := u.DeleteBid(ctx, theirs); !errors.Is(err, session.ErrCantWithdraw) {
		t.Errorf("another's bid: %v", err)
	}
	if err := u.DeleteBid(ctx, first); err != nil {
		t.Fatal(err)
	}
	m.FailNext(session.ErrRefused)
	if err := u.DeleteBid(ctx, second); !errors.Is(err, session.ErrCantWithdraw) {
		t.Errorf("refused: %v", err)
	}
	m.SetStatus("m1", agent.ListingSold)
	if err := u.DeleteBid(ctx, second); !errors.Is(err, session.ErrCantWithdraw) {
		t.Errorf("sold: %v", err)
	}
	if err := u.DeleteBid(ctx, first); err != nil {
		t.Errorf("taken back before the sale: %v", err)
	}
	left, _ := u.Bids(ctx, "m1")
	if len(left.Bids) != 2 || string(left.Bids[0].ID) != theirs {
		t.Errorf("left %+v", left.Bids)
	}
}

// A changed or read whose ctx ended doesn't reach the fake.
func TestAnEndedContextReachesNothing(t *testing.T) {
	m := New(time.Now)
	m.AddListing(Listing{ItemID: "m1", PriceType: "MIN_BID", MinBidCents: 20000})
	u := m.AsUser()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := u.StartChat(ctx, "m1", "Hoi"); !errors.Is(err, session.ErrUnclear) {
		t.Errorf("a change: %v", err)
	}
	if err := u.PlaceBid(ctx, "m1", 25000); !errors.Is(err, session.ErrUnclear) {
		t.Errorf("a bid: %v", err)
	}
	if _, err := u.Conversations(ctx); err == nil || errors.Is(err, session.ErrUnclear) {
		t.Errorf("a read: %v", err)
	}
	if len(m.Received()) != 0 {
		t.Errorf("received %+v", m.Received())
	}
}

// A seller's script that panics leaves the fake usable.
func TestAPanickingScriptLeavesTheFakeUsable(t *testing.T) {
	m := New(time.Now)
	m.AddListing(Listing{ItemID: "m1", PriceType: "FIXED"})
	m.OnReceive(func(Received) { panic("the script broke") })
	func() {
		defer func() { _ = recover() }()
		_, _ = m.Send("m1", "Hoi")
	}()
	m.OnReceive(nil)
	if _, err := m.Send("m1", "Nog iets"); err != nil || len(m.Messages("m1")) != 2 {
		t.Fatalf("after the panic: %v", err)
	}
}

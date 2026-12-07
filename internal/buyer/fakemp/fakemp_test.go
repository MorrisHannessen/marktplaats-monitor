package fakemp

import (
	"errors"
	"testing"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/buyer/agent"
)

func TestChatAndInbox(t *testing.T) {
	at := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	m := New(func() time.Time { return at })
	m.AddListing(Listing{ItemID: "m1", PriceType: "FIXED", AskingCents: 30000})
	var got []Received
	m.OnReceive(func(r Received) { got = append(got, r); m.SellerWrites(r.ItemID, "Ja, hij is er nog") })
	id, err := m.Send("m1", "Hoi, is hij er nog?")
	if err != nil || id == "" {
		t.Fatal(id, err)
	}
	if len(got) != 1 || got[0].ID != id || got[0].Text != "Hoi, is hij er nog?" {
		t.Fatalf("the seller got %+v", got)
	}
	msgs, cursor := m.NewMessages(0)
	if len(msgs) != 1 || msgs[0].From != Seller || cursor != 2 {
		t.Fatalf("inbox: %+v %d", msgs, cursor)
	}
	if msgs, _ := m.NewMessages(cursor); len(msgs) != 0 {
		t.Fatalf("read twice: %+v", msgs)
	}
	if _, err := m.PlaceBid("m1", 100); !errors.Is(err, ErrNoBids) {
		t.Fatalf("a bid on a fixed price: %v", err)
	}
	m.SetStatus("m1", agent.ListingSold)
	if _, err := m.Send("m1", "Nog één vraag"); !errors.Is(err, ErrSold) {
		t.Fatalf("on a sold listing: %v", err)
	}
	m.FailNext(ErrLoggedOut)
	m.SetStatus("m1", agent.ListingOpen)
	if _, err := m.Send("m1", "x"); !errors.Is(err, ErrLoggedOut) {
		t.Fatalf("logged out: %v", err)
	}
	if len(m.Received()) != 1 {
		t.Fatalf("a failed send reached the seller: %+v", m.Received())
	}
}

func TestBids(t *testing.T) {
	m := New(time.Now)
	m.AddListing(Listing{ItemID: "m2", PriceType: "MIN_BID", AskingCents: 20000, MinBidCents: 10000})
	if _, err := m.PlaceBid("m2", 9000); !errors.Is(err, ErrBidTooLow) {
		t.Fatalf("under the minimum: %v", err)
	}
	if _, err := m.PlaceBid("m2", 12000); err != nil {
		t.Fatal(err)
	}
	m.OtherBids("m2", 15000)
	l, _ := m.Listing("m2")
	if l.HighestBidCents != 15000 || l.OurBidCents != 12000 || l.Bids != 2 {
		t.Fatalf("outbid: %+v", l)
	}
	if _, err := m.PlaceBid("m2", 15000); !errors.Is(err, ErrBidTooLow) {
		t.Fatalf("equal to the highest: %v", err)
	}
	if _, err := m.WithdrawBid("m2"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.WithdrawBid("m2"); !errors.Is(err, ErrNoBid) {
		t.Fatalf("withdrawn twice: %v", err)
	}
	r := m.Received()
	if len(r) != 2 || r[0].Kind != buyer.SendBid || r[1].Kind != buyer.SendWithdrawBid {
		t.Fatalf("received %+v", r)
	}
}

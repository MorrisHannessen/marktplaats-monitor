package store

import (
	"errors"
	"testing"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/scam"
)

// #133: what the app knows of a negotiation's listing, from its own data.
func TestListingNow(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	if _, err := s.ListingNow(ctx, "0192f3a4-0000-7000-8000-000000000001", now); !errors.Is(err, ErrNegotiationNotFound) {
		t.Fatalf("unknown negotiation: %v", err)
	}

	// Never seen by the product: gone.
	unseen := startNegotiation(t, s, newNegotiation(admin, watch, "m40"), now)
	if v, err := s.ListingNow(ctx, unseen, now); err != nil || v.Status != "gone" {
		t.Fatalf("unseen: %+v %v", v, err)
	}

	onSale(t, s, watch, admin, "m41", now)
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m41"), now)
	v, err := s.ListingNow(ctx, id, now)
	if err != nil || v.Status != "open" || v.AskingCents == nil || *v.AskingCents != 30000 || v.PriceType != "FIXED" || v.Bids != 0 {
		t.Fatalf("on sale: %+v %v", v, err)
	}
	// Not seen for a while: unknown, not open.
	if v, err := s.ListingNow(ctx, id, now.Add(ListingFresh+time.Minute)); err != nil || v.Status != "" {
		t.Fatalf("not seen lately: %+v %v", v, err)
	}

	// The bids the inbox reader read count while fresh.
	if err := s.RecordListingBids(ctx, id, ListingBids{HighestCents: 18000, OursCents: 15000, Bids: 3}, now); err != nil {
		t.Fatal(err)
	}
	if v, err := s.ListingNow(ctx, id, now.Add(time.Minute)); err != nil || v.HighestBidCents != 18000 || v.OurBidCents != 15000 || v.Bids != 3 || !v.BidsRead {
		t.Fatalf("read bids: %+v %v", v, err)
	}
	if v, err := s.ListingNow(ctx, id, now.Add(ReadBidsFresh+time.Minute)); err != nil || v.HighestBidCents != 0 || v.Bids != 0 || v.BidsRead {
		t.Fatalf("stale bids: %+v %v", v, err)
	}

	// The product archived: gone.
	execSQL(t, s, `UPDATE watches SET archived_at = now() WHERE id = $1`, watch)
	if v, err := s.ListingNow(ctx, id, now); err != nil || v.Status != "gone" {
		t.Fatalf("archived product: %+v %v", v, err)
	}
}

// #132: a yes is checked again; a step that no longer holds isn't applied,
// the question is superseded and the AI thinks again. A no still counts.
func TestYesRechecked(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	yes := func(a Approval) error {
		_, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: a.ID, Account: admin, Answer: buyer.Yes, Via: buyer.Dashboard}, now)
		return err
	}
	bids := func(id string) int {
		return countRows(t, s, `SELECT count(*) FROM buyer_actions WHERE negotiation_id = $1 AND kind = 'bid'`, id)
	}
	setMax := func(cents int64) {
		view, err := s.BuyRules(ctx, watch, admin)
		if err != nil {
			t.Fatal(err)
		}
		r := askRules()
		r.Price.MaxCents = &cents
		if _, err := s.SaveBuyRules(ctx, watch, admin, r, view.Revision); err != nil {
			t.Fatal(err)
		}
	}
	withMax := func(item string, cents int64) string {
		in := newNegotiation(admin, watch, item)
		in.Rules.Price.MaxCents = &cents
		return startNegotiation(t, s, in, now)
	}

	// The listing is gone: a yes no longer holds, a no still counts.
	gone := startNegotiation(t, s, newNegotiation(admin, watch, "m50"), now)
	rulesOn(t, s, watch, admin)
	a := askPrice(t, s, gone, now, 27000)
	if err := yes(a); !errors.Is(err, ErrApprovalNoLongerHolds) {
		t.Fatalf("gone listing: %v", err)
	}
	if bids(gone) != 0 || countRows(t, s, `SELECT count(*) FROM approvals WHERE id = $1 AND status = 'superseded'`, a.ID) != 1 {
		t.Fatal("a yes that no longer holds was applied")
	}
	if countRows(t, s, `SELECT count(*) FROM negotiation_events WHERE negotiation_id = $1 AND kind = 'reason' AND reason LIKE 'ja geldt niet meer:%'`, gone) != 1 {
		t.Fatal("no reason in the timeline")
	}
	if countRows(t, s, `SELECT count(*) FROM negotiations WHERE id = $1 AND wake_at IS NOT NULL`, gone) != 1 {
		t.Fatal("the AI isn't woken to think again")
	}
	if _, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: askPrice(t, s, gone, now, 26000).ID, Account: admin, Answer: buyer.No, Via: buyer.Dashboard}, now); err != nil {
		t.Fatalf("a no on a gone listing: %v", err)
	}

	// The max lowered below the amount since the question: refused.
	mustRecord(t, s, []marktplaats.Product{sample("m51", 30000)}, manualTestConfig(), now)
	lowered := withMax("m51", 28000)
	a = askPrice(t, s, lowered, now, 27000)
	setMax(26000)
	if err := yes(a); !errors.Is(err, ErrApprovalNoLongerHolds) || bids(lowered) != 0 {
		t.Fatalf("lowered max: %v", err)
	}

	// Raised: the user said yes to this amount, it holds.
	mustRecord(t, s, []marktplaats.Product{sample("m52", 30000)}, manualTestConfig(), now)
	raised := withMax("m52", 28000)
	a = askPrice(t, s, raised, now, 27000)
	setMax(30000)
	if err := yes(a); err != nil || bids(raised) != 1 {
		t.Fatalf("raised max: %v, %d bids", err, bids(raised))
	}

	// Koopregels off since: refused.
	mustRecord(t, s, []marktplaats.Product{sample("m53", 30000)}, manualTestConfig(), now)
	off := startNegotiation(t, s, newNegotiation(admin, watch, "m53"), now)
	a = askPrice(t, s, off, now, 27000)
	view, err := s.BuyRules(ctx, watch, admin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveBuyRules(ctx, watch, admin, config.DefaultBuyRules(), view.Revision); err != nil {
		t.Fatal(err)
	}
	if err := yes(a); !errors.Is(err, ErrApprovalNoLongerHolds) || bids(off) != 0 {
		t.Fatalf("Koopregels off: %v", err)
	}
}

// #132: a yes against the listing and the scam check as they are now.
func TestYesRecheckedListing(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	rulesOn(t, s, watch, admin)
	yes := func(a Approval) error {
		_, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: a.ID, Account: admin, Answer: buyer.Yes, Via: buyer.Dashboard}, now)
		return err
	}

	// Reserved since: a held bid no longer holds.
	p := sample("m60", 20000)
	mustRecord(t, s, []marktplaats.Product{p}, manualTestConfig(), now)
	reserved := startNegotiation(t, s, newNegotiation(admin, watch, "m60"), now)
	a := askPrice(t, s, reserved, now, 19000)
	p.Reserved = true
	withReserved := manualTestConfig()
	withReserved.Search.IncludeReserved = true
	mustRecord(t, s, []marktplaats.Product{p}, withReserved, now.Add(time.Second))
	if err := yes(a); !errors.Is(err, ErrApprovalNoLongerHolds) {
		t.Fatalf("a bid on a reserved listing: %v", err)
	}

	// A bid listing, bidding on those turned off since.
	b := sample("m61", 20000)
	b.PriceType = "MIN_BID"
	mustRecord(t, s, []marktplaats.Product{b}, manualTestConfig(), now)
	in := newNegotiation(admin, watch, "m61")
	in.PriceType = "MIN_BID"
	in.Rules.BidListings.Allowed = true
	bidding := startNegotiation(t, s, in, now)
	if err := yes(askPrice(t, s, bidding, now, 19000)); !errors.Is(err, ErrApprovalNoLongerHolds) {
		t.Fatalf("bid listings off: %v", err)
	}

	// The scam check found a likely scam since.
	c := sample("m62", 20000)
	mustRecord(t, s, []marktplaats.Product{c}, manualTestConfig(), now)
	scammy := startNegotiation(t, s, newNegotiation(admin, watch, "m62"), now)
	a = askPrice(t, s, scammy, now, 19000)
	check := scam.AICheck{Percent: 90, Verdict: "likely_scam", Summary: "Odd", Reasons: []string{}, OddDetails: []string{}, Complete: true, Model: "test", CheckedMS: now.UnixMilli()}
	if err := s.SaveAICheck(ctx, c, check); err != nil {
		t.Fatal(err)
	}
	if err := yes(a); !errors.Is(err, ErrApprovalNoLongerHolds) {
		t.Fatalf("a likely scam since: %v", err)
	}
}

package scraper

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"marktplaats-monitor/internal/deals"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/store"
	"marktplaats-monitor/internal/testkit"
)

// bidSearcher finds three fixed prices, three "Bieden vanaf" listings and
// one "Bieden" without an amount, all of the same Mac mini.
type bidSearcher struct{}

func bidProducts() []marktplaats.Product {
	products := []marktplaats.Product{}
	for i, p := range []struct {
		kind  string
		price int64
	}{{"FIXED", 10000}, {"FIXED", 11000}, {"FIXED", 12000}, {"MIN_BID", 11500}, {"MIN_BID", 12500}, {"MIN_BID", 13000}, {"FAST_BID", 0}} {
		products = append(products, marktplaats.Product{ID: fmt.Sprintf("m%d", i), Title: "Mac mini M2 256GB gebruikt", PriceCents: ptr(p.price), PriceType: p.kind,
			URL: fmt.Sprintf("https://www.marktplaats.nl/v/m%d", i), Seller: marktplaats.Seller{ID: int64(100 + i), Name: "Verkoper"}})
	}
	return products
}

func (bidSearcher) Search(context.Context, marktplaats.SearchConfig) (marktplaats.SearchResult, error) {
	return marktplaats.SearchResult{Products: bidProducts(), Total: 7}, nil
}

// bidPages answers the listing pages: the bids per listing, or an error.
type bidPages struct {
	fakeInspector
	bids   map[string][]marktplaats.Bid
	errs   map[string]error
	read   []string
	onRead func(id string)
}

func (b *bidPages) CheckListing(_ context.Context, p marktplaats.Product) (marktplaats.ListingCheck, error) {
	b.read = append(b.read, p.ID)
	if b.onRead != nil {
		b.onRead(p.ID)
	}
	if err := b.errs[p.ID]; err != nil {
		return marktplaats.ListingCheck{}, err
	}
	return marktplaats.ListingCheck{Bids: b.bids[p.ID]}, nil
}

func readCheck(t *testing.T, s *store.Store, id string, now time.Time) deals.PriceCheck {
	t.Helper()
	check, err := s.GetPriceCheck(context.Background(), testkit.Admin(t, s.DB), id, now)
	if err != nil || check.Status != "done" {
		t.Fatal(check, err)
	}
	var result deals.PriceCheck
	if err := json.Unmarshal(check.Result, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func bidItem(t *testing.T, c deals.PriceCheck, id string) deals.PriceItem {
	t.Helper()
	for _, it := range c.BidItems() {
		if it.ID == id {
			return *it
		}
	}
	t.Fatalf("no bid listing %s in %+v", id, c)
	return deals.PriceItem{}
}

// After the price, the scraper reads the bids of the bid listings from their
// pages and stores the check again; a later check reuses them for a while.
func TestPriceCheckReadsBids(t *testing.T) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	sc, s := testScraper(t, bidSearcher{}, &now)
	pages := &bidPages{
		bids: map[string][]marktplaats.Bid{
			"m3": {{Cents: 10000, At: now.Add(-3 * time.Hour)}, {Cents: 9000, At: now.Add(-48 * time.Hour)}},
			"m6": {{Cents: 8000, At: now.Add(-40 * 24 * time.Hour)}},
		},
		errs: map[string]error{"m4": fmt.Errorf("listing removed: %w", marktplaats.ErrListingUnreadable)},
	}
	sc.Inspector = pages
	ctx := context.Background()
	id, err := s.StartPriceCheckWithBids(ctx, testkit.Admin(t, s.DB), "Mac mini M2", now)
	if err != nil {
		t.Fatal(err)
	}
	if worked, err := sc.RunPriceCheck(ctx); !worked || err != nil {
		t.Fatal(worked, err)
	}
	if fmt.Sprint(pages.read) != "[m3 m4 m5 m6]" {
		t.Fatalf("pages read: %v", pages.read)
	}
	result := readCheck(t, s, id, now)
	if result.BidsWaiting || len(result.Groups) != 1 || len(result.Groups[0].Items) != 6 || len(result.Groups[0].Unpriced) != 1 {
		t.Fatalf("%+v", result)
	}
	m3 := bidItem(t, result, "m3")
	if m3.BidState != deals.BidsRead || m3.BidCount != 2 || m3.Bids[0] != (deals.Bid{Cents: 10000, AtMS: now.Add(-3 * time.Hour).UnixMilli()}) {
		t.Fatalf("m3: %+v", m3)
	}
	if m4 := bidItem(t, result, "m4"); m4.BidState != deals.BidsUnread || m4.Bids != nil {
		t.Fatalf("m4: %+v", m4)
	}
	if m5 := bidItem(t, result, "m5"); m5.BidState != deals.BidsRead || m5.BidCount != 0 {
		t.Fatalf("m5: %+v", m5)
	}
	if m6 := bidItem(t, result, "m6"); m6.BidState != deals.BidsRead || m6.PriceType != "FAST_BID" || m6.Bids[0].Cents != 8000 {
		t.Fatalf("m6: %+v", m6)
	}
	for _, it := range result.Groups[0].Items {
		if it.PriceType == "FIXED" && (it.BidState != "" || it.Bids != nil) {
			t.Fatalf("fixed price with bids: %+v", it)
		}
	}

	// An hour later the bids read are reused; the page that failed is read again.
	now = now.Add(time.Hour + store.SharedRequestGap)
	pages.read, pages.errs = nil, nil
	id, err = s.StartPriceCheckWithBids(ctx, testkit.Admin(t, s.DB), "Mac mini M2", now)
	if err != nil {
		t.Fatal(err)
	}
	if worked, err := sc.RunPriceCheck(ctx); !worked || err != nil {
		t.Fatal(worked, err)
	}
	if fmt.Sprint(pages.read) != "[m4]" {
		t.Fatalf("pages read again: %v", pages.read)
	}
	if m3 := bidItem(t, readCheck(t, s, id, now), "m3"); m3.BidState != deals.BidsRead || m3.BidCount != 2 {
		t.Fatalf("m3 not reused: %+v", m3)
	}

	// After store.ListingBidsAge they are read again.
	now = now.Add(store.ListingBidsAge + time.Minute)
	pages.read = nil
	if _, err = s.StartPriceCheckWithBids(ctx, testkit.Admin(t, s.DB), "Mac mini M2", now); err != nil {
		t.Fatal(err)
	}
	if worked, err := sc.RunPriceCheck(ctx); !worked || err != nil {
		t.Fatal(worked, err)
	}
	if fmt.Sprint(pages.read) != "[m3 m4 m5 m6]" {
		t.Fatalf("old bids reused: %v", pages.read)
	}
}

// Reading bids stops when another price check waits for the scraper, or
// Marktplaats refuses; the listings left say they weren't read.
func TestPriceCheckBidsStopEarly(t *testing.T) {
	for name, test := range map[string]struct {
		stop func(t *testing.T, s *store.Store, pages *bidPages, now time.Time)
	}{
		"another price check": {func(t *testing.T, s *store.Store, pages *bidPages, now time.Time) {
			pages.onRead = func(string) {
				var other string
				if err := s.DB.QueryRow(context.Background(), "INSERT INTO users (email, salt, password_hash) VALUES ('other@example.com', '\\x00', '\\x00') RETURNING id").Scan(&other); err != nil {
					t.Fatal(err)
				}
				if _, err := s.StartPriceCheck(context.Background(), other, "iPhone 13", now); err != nil {
					t.Fatal(err)
				}
				pages.onRead = nil
			}
		}},
		"refused": {func(t *testing.T, s *store.Store, pages *bidPages, now time.Time) {
			pages.errs = map[string]error{"m4": marktplaats.ErrSellerChecksPaused}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
			sc, s := testScraper(t, bidSearcher{}, &now)
			pages := &bidPages{}
			sc.Inspector = pages
			test.stop(t, s, pages, now)
			id, err := s.StartPriceCheckWithBids(context.Background(), testkit.Admin(t, s.DB), "Mac mini M2", now)
			if err != nil {
				t.Fatal(err)
			}
			if worked, err := sc.RunPriceCheck(context.Background()); !worked || err != nil {
				t.Fatal(worked, err)
			}
			result := readCheck(t, s, id, now)
			if result.BidsWaiting {
				t.Fatal("still waiting for bids")
			}
			if m3 := bidItem(t, result, "m3"); m3.BidState != deals.BidsRead {
				t.Fatalf("m3: %+v", m3)
			}
			for _, left := range []string{"m5", "m6"} {
				if it := bidItem(t, result, left); it.BidState != deals.BidsUnread {
					t.Fatalf("%s: %+v", left, it)
				}
			}
			if len(pages.read) > 2 {
				t.Fatalf("kept reading: %v", pages.read)
			}
		})
	}
}

// Without an inspector (seller checks off) the bids aren't read, and the
// page doesn't wait for them.
func TestPriceCheckWithoutInspectorReadsNoBids(t *testing.T) {
	now := time.Now()
	sc, s := testScraper(t, bidSearcher{}, &now)
	id, err := s.StartPriceCheckWithBids(context.Background(), testkit.Admin(t, s.DB), "Mac mini M2", now)
	if err != nil {
		t.Fatal(err)
	}
	if worked, err := sc.RunPriceCheck(context.Background()); !worked || err != nil {
		t.Fatal(worked, err)
	}
	result := readCheck(t, s, id, now)
	if result.BidsWaiting || bidItem(t, result, "m3").BidState != deals.BidsUnread {
		t.Fatalf("%+v", result)
	}
}

// A check that didn't ask for bids (adding a product) reads no listing pages.
func TestPriceCheckWithoutBidsReadsNoPages(t *testing.T) {
	now := time.Now()
	sc, s := testScraper(t, bidSearcher{}, &now)
	pages := &bidPages{}
	sc.Inspector = pages
	id, err := s.StartPriceCheck(context.Background(), testkit.Admin(t, s.DB), "Mac mini M2", now)
	if err != nil {
		t.Fatal(err)
	}
	if worked, err := sc.RunPriceCheck(context.Background()); !worked || err != nil {
		t.Fatal(worked, err)
	}
	if result := readCheck(t, s, id, now); result.BidsWaiting || len(pages.read) != 0 || bidItem(t, result, "m3").BidState != deals.BidsUnread {
		t.Fatalf("%+v %v", result, pages.read)
	}
}

// A check deleted while its bids are read (forget-seller, its age): the
// reading stops, without an error.
func TestPriceCheckDeletedWhileReadingBids(t *testing.T) {
	now := time.Now()
	sc, s := testScraper(t, bidSearcher{}, &now)
	pages := &bidPages{}
	sc.Inspector = pages
	id, err := s.StartPriceCheckWithBids(context.Background(), testkit.Admin(t, s.DB), "Mac mini M2", now)
	if err != nil {
		t.Fatal(err)
	}
	pages.onRead = func(string) { execSQL(t, s, `DELETE FROM search_jobs WHERE id = $1`, id) }
	if worked, err := sc.RunPriceCheck(context.Background()); !worked || err != nil {
		t.Fatal(worked, err)
	}
	if fmt.Sprint(pages.read) != "[m3]" {
		t.Fatalf("kept reading: %v", pages.read)
	}
}

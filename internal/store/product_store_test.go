package store

import (
	"context"
	"reflect"
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/scam"
)

// Two watches that see the same listing share its document, but each keeps
// the price and distance it saw itself.
func TestWatchesKeepTheirOwnPriceAndDistance(t *testing.T) {
	a := testStore(t)
	cfg := manualTestConfig()
	now := time.Now()
	near := sample("m1", 20000)
	near.DistanceMeters = ptr(1200)
	mustRecord(t, a, []marktplaats.Product{near}, cfg, now)
	b := newWatch(t, a, cfg)
	far := sample("m1", 18000)
	far.Title = "PS5 disc console, price lowered"
	far.DistanceMeters = ptr(45000)
	mustRecord(t, b, []marktplaats.Product{far}, cfg, now.Add(time.Minute))
	for _, tc := range []struct {
		store    *Store
		price    int64
		distance int
	}{{a, 20000, 1200}, {b, 18000, 45000}} {
		products, err := tc.store.Products(10, 0)
		if err != nil || len(products) != 1 {
			t.Fatal(products, err)
		}
		p := products[0]
		if *p.PriceCents != tc.price || *p.DistanceMeters != tc.distance || p.Title != far.Title {
			t.Errorf("watch %s: price %d, distance %d, title %q; want %d, %d and the newest title", tc.store.WatchID, *p.PriceCents, *p.DistanceMeters, p.Title, tc.price, tc.distance)
		}
	}
}

// Checks are split between the databases; reading them back gives what was
// saved.
func TestChecksRoundTrip(t *testing.T) {
	s, now := testStore(t), time.Now().Truncate(time.Millisecond)
	p := sample("m1", 20000)
	p.Seller = marktplaats.Seller{ID: 7, Name: "Seller"}
	match := sample("m2", 19000)
	match.Seller = marktplaats.Seller{ID: 8, Name: "Other seller"}
	mustRecord(t, s, []marktplaats.Product{p, match}, manualTestConfig(), now)
	years := 3
	protected := true
	listing := marktplaats.ListingCheck{ActiveYears: &years, Business: true, Description: "Full text", Images: 4, CheckedMS: now.UnixMilli(),
		ImageURLs: []string{"https://images.marktplaats.com/a.jpg"}, PostedMS: now.Add(-time.Hour).UnixMilli(), Views: 12, Favorites: 2,
		BuyerProtection: &protected, BuyItNow: true, CountryLevel: true, PhotosChecked: 3,
		PhotoMatches: []marktplaats.PhotoMatch{{ItemID: "m2"}}}
	seller := marktplaats.SellerCheck{BankVerified: true, PhoneVerified: true, Reviews: 9, Rating: 4.5, CheckedMS: now.UnixMilli()}
	ai := scam.AICheck{Percent: 40, Verdict: "suspicious", Summary: "Odd", Reasons: []string{"Low price"}, OddDetails: []string{}, AIWritten: true,
		PriceCents: ptr(int64(20000)), Complete: true, Model: "test", CheckedMS: now.UnixMilli()}
	ctx := context.Background()
	if err := s.SaveListingCheck(ctx, p, listing); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSellerCheck(ctx, p.Seller.ID, seller); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveAICheck(ctx, p, ai); err != nil {
		t.Fatal(err)
	}
	gotListing, gotSeller, gotAI, err := s.Checks(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	listing.PhotoMatches = []marktplaats.PhotoMatch{{ItemID: "m2", Title: match.Title, URL: match.URL, SellerID: 8, SellerName: "Other seller", SeenMS: now.UnixMilli()}}
	if !reflect.DeepEqual(*gotListing, listing) {
		t.Errorf("listing check:\n got %+v\nwant %+v", *gotListing, listing)
	}
	if *gotSeller != seller {
		t.Errorf("seller check: got %+v, want %+v", *gotSeller, seller)
	}
	if !reflect.DeepEqual(*gotAI, ai) {
		t.Errorf("AI check: got %+v, want %+v", *gotAI, ai)
	}
}

// An alert whose listing MongoDB does not have is cancelled, so it cannot
// hold a place in every batch of pending alerts.
func TestAlertWithoutListingIsCancelled(t *testing.T) {
	s := testStore(t)
	cfg := manualTestConfig()
	mustRecord(t, s, nil, cfg, time.Now())
	execSQL(t, s, `INSERT INTO watch_listings (watch_id, item_id, first_seen_at, last_seen_at, price_type) VALUES ($1, 'm777', now(), now(), 'FIXED')`, s.WatchID)
	execSQL(t, s, `INSERT INTO alerts (watch_id, item_id, kind, event_key, search_key, price_type) VALUES ($1, 'm777', 'new', 'new:m777', $2, 'FIXED')`, s.WatchID, cfg.Search.Key())
	alerts, err := s.Pending()
	if err != nil || len(alerts) != 0 {
		t.Fatal(alerts, err)
	}
	var state string
	if err := s.DB.QueryRow(t.Context(), `SELECT state FROM alerts WHERE event_key = 'new:m777'`).Scan(&state); err != nil || state != "cancelled" {
		t.Fatalf("alert state %q, %v; want cancelled", state, err)
	}
}

// offered_since keeps its milliseconds, so the search key survives a reload.
func TestOfferedSinceKeepsTheSearchKey(t *testing.T) {
	s := testStore(t)
	cfg := manualTestConfig()
	cfg.Search.OfferedSince = "2026-10-01T10:00:00.123+02:00"
	ensureWatch(t, s, cfg)
	loaded, _, err := s.LoadSettings(config.DefaultConfig())
	if err != nil || loaded.Search.Key() != cfg.Search.Key() {
		t.Fatalf("search key changed: %q, %v", loaded.Search.OfferedSince, err)
	}
}

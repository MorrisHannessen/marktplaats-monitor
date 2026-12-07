package scraper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/store"
)

func TestCycleCooldownAndWatchLease(t *testing.T) {
	s := testStore(t)
	c := manualTestConfig()
	now := time.Now()
	searcher := &fakeSearcher{Products: []marktplaats.Product{sample("m1", 20000)}}
	r := &Runner{Store: asScraper(t, s), Config: c, Searcher: searcher, Now: func() time.Time { return now }}
	if _, err := cycle(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if _, err := cycle(context.Background(), r); !errors.Is(err, store.ErrNotDue) {
		t.Fatal(err)
	}
	if searcher.Calls != 1 {
		t.Fatal("extra HTTP request during cooldown")
	}
	// Another scraper, with a request slot of its own, claims the due watch
	// and crashes: the watch stays its own until the lease runs out.
	now = now.Add(6 * time.Minute)
	other, err := store.OpenStore(t.Context(), s.DB, s.Mongo, "scraper-2", s.Keys)
	if err != nil {
		t.Fatal(err)
	}
	other.Clock = func() time.Time { return now }
	if _, err := other.ClaimWatch(context.Background(), now, store.ClaimOptions{Only: s.WatchID}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(6 * time.Minute)
	if _, err := cycle(context.Background(), r); !errors.Is(err, store.ErrNotDue) {
		t.Fatal("second scraper took a watch under an unexpired lease", err)
	}
	now = now.Add(store.WatchLease)
	if _, err := cycle(context.Background(), r); err != nil || searcher.Calls != 2 {
		t.Fatal("expired lease not taken over", err)
	}
}

func TestSourceRateLimitPersists(t *testing.T) {
	s := testStore(t)
	c := manualTestConfig()
	now := time.Now()
	f := &fakeSearcher{Err: &marktplaats.RequestError{Message: "rate limited", RetryAfter: 2 * time.Hour}}
	r := &Runner{Store: asScraper(t, s), Config: c, Searcher: f, Now: func() time.Time { return now }}
	_, _ = cycle(context.Background(), r)
	st, _ := s.Status()
	if st.NextPollMS < now.Add(2*time.Hour).UnixMilli() || st.LastSuccessMS != 0 {
		t.Fatal(st)
	}
	_, _ = cycle(context.Background(), r)
	if f.Calls != 1 {
		t.Fatal("retried early")
	}
}

func TestSourceBlockPersistsUntilResume(t *testing.T) {
	s := testStore(t)
	c := manualTestConfig()
	now := time.Now()
	f := &fakeSearcher{Err: &marktplaats.RequestError{Message: "HTTP 403", Stop: true}}
	r := &Runner{Store: asScraper(t, s), Config: c, Searcher: f, Now: func() time.Time { return now }}
	_, _ = cycle(context.Background(), r)
	now = now.Add(time.Hour)
	_, err := cycle(context.Background(), r)
	if !errors.Is(err, store.ErrNotDue) || f.Calls != 1 {
		t.Fatal("retried blocked endpoint")
	}
	if err = s.Resume(); err != nil {
		t.Fatal(err)
	}
	f.Err = nil
	f.Products = []marktplaats.Product{}
	if _, err = cycle(context.Background(), r); err != nil {
		t.Fatal(err)
	}
}

// A cycle stores what the search returned in MongoDB: the listing with its
// raw data, the seller, and a record of the search itself.
func TestCycleStoresListingsSellersAndSearch(t *testing.T) {
	s := testStore(t)
	cfg := manualTestConfig()
	first := sample("m1", 20000)
	first.Seller = marktplaats.Seller{ID: 7, Name: "Shop", Verified: true, Business: true}
	first.ShowsWebsite = true
	first.Attributes = []marktplaats.Attribute{{Key: "delivery", Value: "Verzenden"}, {Key: "condition", Value: "Zo goed als nieuw"}}
	first.ImageURLs = []string{"https://images.marktplaats.com/api/v1/listing-mp-p/images/aa/1?rule=ecg_mp_eps$_#.jpg"}
	first.Raw = json.RawMessage(`{"itemId":"m1","priceInfo":{"priceCents":20000}}`)
	second := sample("m2", 15000)
	f := &fakeSearcher{Products: []marktplaats.Product{first, second}}
	now := time.Now()
	r := Runner{Store: asScraper(t, s), Config: cfg, Searcher: f, Now: func() time.Time { return now }}
	if _, err := cycle(context.Background(), &r); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	listings, err := s.Mongo.FindListings(ctx, []string{"m1", "m2"})
	if err != nil || len(listings) != 2 {
		t.Fatalf("listings: %v %v", listings, err)
	}
	l := listings["m1"]
	if l.Title != first.Title || *l.PriceCents != 20000 || *l.SellerID != 7 || len(l.Attributes) != 2 || l.Attributes[1].Value != "Zo goed als nieuw" || !slices.Equal(l.ImageURLs, first.ImageURLs) {
		t.Fatalf("listing: %+v", l.SeenListing)
	}
	if got := l.Raw.Lookup("priceInfo", "priceCents").AsInt64(); got != 20000 {
		t.Fatalf("raw listing not stored: %v", l.Raw)
	}
	sellers, err := s.Mongo.FindSellers(ctx, []int64{7})
	if err != nil || sellers[7].Name != "Shop" || !sellers[7].Verified || !sellers[7].ShowsWebsite {
		t.Fatalf("seller: %+v %v", sellers, err)
	}
	searches, err := s.Mongo.FindSearches(ctx, s.WatchID, 10)
	if err != nil || len(searches) != 1 {
		t.Fatalf("searches: %v %v", searches, err)
	}
	got := searches[0]
	if got.ScraperID != store.DefaultScraperID || got.Total != 2 || !slices.Equal(got.ItemIDs, []string{"m1", "m2"}) || !reflect.DeepEqual(got.Params, map[string][]string(cfg.Search.Values())) {
		t.Fatalf("search record: %+v", got)
	}
	products, err := s.Products(10, 0)
	if err != nil || len(products) != 2 {
		t.Fatalf("products: %v %v", products, err)
	}
	var back marktplaats.Product
	for _, p := range products {
		if p.ID == "m1" {
			back = p
		}
	}
	if back.Seller != first.Seller || back.Description != first.Description || back.Delivery != first.Delivery || back.City != first.City {
		t.Fatalf("product read back from MongoDB: %+v, want %+v", back, first)
	}
	st, err := s.Status()
	if err != nil || st.LastResult == nil || st.LastResult.Fetched != 2 || st.LastResult.New != 2 || st.Checking {
		t.Fatalf("last result not kept for the dashboard: %+v %v", st, err)
	}
}

type discoverySearcher struct {
	requests []marktplaats.SearchConfig
	fail     bool
}

func (s *discoverySearcher) Search(_ context.Context, cfg marktplaats.SearchConfig) (marktplaats.SearchResult, error) {
	s.requests = append(s.requests, cfg)
	if s.fail {
		return marktplaats.SearchResult{}, &marktplaats.RequestError{Message: "wait", RetryAfter: time.Minute}
	}
	return marktplaats.SearchResult{Products: []marktplaats.Product{dealProduct("m1", 24000)}, Total: 1}, nil
}

func TestDiscoveryRotatesWithoutMoreRequestsOrNewBaselines(t *testing.T) {
	s, c, now := testStore(t), dealConfig(), time.Now()
	f := &discoverySearcher{}
	r := Runner{Store: asScraper(t, s), Config: c, Searcher: f, Now: func() time.Time { return now }}
	for i := 0; i < 7; i++ {
		got, err := cycle(context.Background(), &r)
		if err != nil {
			t.Fatal(err)
		}
		if got.Baseline != (i == 0) {
			t.Fatal("rotating window changed baseline")
		}
		search := f.requests[i]
		if i%2 == 0 && (search.SortBy != "SORT_INDEX" || search.Offset != 0) {
			t.Fatal(search)
		}
		if i%2 == 1 && (search.SortBy != "PRICE" || search.SortOrder != "INCREASING" || search.Offset != (i/2)*c.Search.Limit) {
			t.Fatal(search)
		}
		if search.MaxPrice != nil {
			t.Fatal("alert ceiling capped discovery")
		}
		if i%2 == 1 && (search.ParentCategoryID == nil || *search.ParentCategoryID != 356 || search.CategoryID == nil || *search.CategoryID != 2954) {
			t.Fatal("PS5 cheap sweep did not select console category")
		}
		if i%2 == 0 && search.CategoryID != nil {
			t.Fatal("newest sweep was unexpectedly narrowed")
		}
		now = now.Add(time.Hour)
	}
	if len(f.requests) != 7 {
		t.Fatal("extra requests made")
	}
	f.fail = true
	if _, err := cycle(context.Background(), &r); err == nil {
		t.Fatal("expected failure")
	}
	failed := f.requests[7]
	now = now.Add(time.Hour)
	f.fail = false
	if _, err := cycle(context.Background(), &r); err != nil {
		t.Fatal(err)
	}
	if f.requests[8].Values().Encode() != failed.Values().Encode() {
		t.Fatal("failure advanced discovery cursor")
	}
}

// A seller who objected (forget-seller) is dropped from a search before
// anything about them is logged, stored or alerted.
func TestCycleSkipsSellersWhoObjected(t *testing.T) {
	s := testStore(t)
	cfg := manualTestConfig()
	ctx := context.Background()
	if _, err := s.DB.Exec(ctx, `INSERT INTO skipped_sellers (seller_id) VALUES (8)`); err != nil {
		t.Fatal(err)
	}
	kept, skipped := sample("m1", 20000), sample("m2", 15000)
	kept.Seller = marktplaats.Seller{ID: 7, Name: "Shop"}
	skipped.Seller = marktplaats.Seller{ID: 8, Name: "Piet"}
	now := time.Now()
	var logs bytes.Buffer
	r := Runner{Store: asScraper(t, s), Config: cfg, Searcher: &fakeSearcher{Products: []marktplaats.Product{kept, skipped}}, Now: func() time.Time { return now }, Logger: slog.New(slog.NewTextHandler(&logs, nil))}
	result, err := cycle(ctx, &r)
	if err != nil {
		t.Fatal(err)
	}
	if out := logs.String(); strings.Contains(out, "id=m2") || !strings.Contains(out, "id=m1") || !strings.Contains(out, "skipped=1") {
		t.Errorf("the seller who objected is in the logs: %s", out)
	}
	if result.Fetched != 1 {
		t.Fatalf("fetched %d, want only the listing of the seller who didn't object", result.Fetched)
	}
	listings, err := s.Mongo.FindListings(ctx, []string{"m1", "m2"})
	if err != nil || len(listings) != 1 || listings["m1"].ID != "m1" {
		t.Fatalf("listings: %v %v", listings, err)
	}
	sellers, err := s.Mongo.FindSellers(ctx, []int64{7, 8})
	if err != nil || len(sellers) != 1 {
		t.Fatalf("sellers: %v %v", sellers, err)
	}
	searches, err := s.Mongo.FindSearches(ctx, s.WatchID, 10)
	if err != nil || len(searches) != 1 || !slices.Equal(searches[0].ItemIDs, []string{"m1"}) {
		t.Fatalf("search record: %+v %v", searches, err)
	}
}

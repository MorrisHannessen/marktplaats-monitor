package scraper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/deals"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/store"
	"marktplaats-monitor/internal/testkit"
)

type querySearcher struct {
	mu      sync.Mutex
	Queries []string
	during  func() // runs while the search is "on the wire"
}

func (s *querySearcher) Search(_ context.Context, c marktplaats.SearchConfig) (marktplaats.SearchResult, error) {
	s.mu.Lock()
	s.Queries = append(s.Queries, c.Query)
	during := s.during
	s.mu.Unlock()
	if during != nil {
		during()
	}
	return marktplaats.SearchResult{Products: []marktplaats.Product{sample("m1", 20000)}, Total: 1}, nil
}

// addWatch makes a watch of the owner that is due at once.
func addWatch(t *testing.T, s *store.Store, query string, enabled bool) *store.Store {
	t.Helper()
	cfg := manualTestConfig()
	cfg.Search.Query, cfg.Monitor.Enabled = query, enabled
	id, err := s.CreateWatch(t.Context(), s.Queries, cfg, testkit.Admin(t, s.DB))
	if err != nil {
		t.Fatal(err)
	}
	return s.ForWatch(id)
}

func testScraper(t *testing.T, searcher marktplaats.Searcher, now *time.Time) (*Scraper, *store.Store) {
	t.Helper()
	s := testStore(t)
	return &Scraper{Store: asScraper(t, s).ForWatch(""), Searcher: searcher, Now: func() time.Time { return *now }, Sleep: noSleep}, s
}

// One scraper checks one watch per request slot, the one due longest first,
// and leaves paused watches alone.
func TestScraperChecksDueWatchesInTurn(t *testing.T) {
	now := time.Now()
	searcher := &querySearcher{}
	sc, s := testScraper(t, searcher, &now)
	a := addWatch(t, s, "ps5", true)
	b := addWatch(t, s, "bicycle", true)
	addWatch(t, s, "paused", false)
	ctx := context.Background()
	for range 2 {
		if _, err := sc.CheckDue(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(searcher.Queries) != 1 || searcher.Queries[0] != "ps5" {
		t.Fatal("more than one search in a request slot", searcher.Queries)
	}
	shared, _ := s.SharedStatus()
	if shared.NextRequestMS < now.Add(59*time.Second).UnixMilli() {
		t.Fatal("request gap missing", shared)
	}
	now = now.Add(store.SharedRequestGap)
	if worked, err := sc.CheckDue(ctx); !worked || err != nil || len(searcher.Queries) != 2 || searcher.Queries[1] != "bicycle" {
		t.Fatal("second watch starved", searcher.Queries, err)
	}
	now = now.Add(store.SharedRequestGap)
	if worked, _ := sc.CheckDue(ctx); worked || len(searcher.Queries) != 2 {
		t.Fatal("interval ignored, or the paused watch checked", searcher.Queries)
	}
	for _, w := range []*store.Store{a, b} {
		if st, _ := w.Status(); st.Products != 1 || st.Checking {
			t.Fatalf("watch was not collected or not let go: %+v", st)
		}
	}
}

// "Check now" goes before watches that are due, also for a paused watch.
func TestRequestedCheckGoesFirstAlsoWhenPaused(t *testing.T) {
	now := time.Now()
	searcher := &querySearcher{}
	sc, s := testScraper(t, searcher, &now)
	addWatch(t, s, "due", true)
	paused := addWatch(t, s, "paused", false)
	if err := (&monitor.Manager{Store: paused}).RequestCheck(); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.CheckDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(searcher.Queries) != 1 || searcher.Queries[0] != "paused" {
		t.Fatal("requested check did not go first", searcher.Queries)
	}
	if st, _ := paused.Status(); st.CheckRequested || st.Products != 1 {
		t.Fatalf("requested check not done: %+v", st)
	}
}

// Saving a watch's settings, or archiving it, while a scraper checks it
// throws the results of that check away, as cancelling it did before.
func TestSettingsChangeDuringCheckDiscardsResults(t *testing.T) {
	for _, change := range []string{"save", "archive"} {
		t.Run(change, func(t *testing.T) {
			now := time.Now()
			searcher := &querySearcher{}
			sc, s := testScraper(t, searcher, &now)
			w := addWatch(t, s, "ps5", true)
			web := monitor.NewFleet(&monitor.Manager{Store: w})
			searcher.during = func() {
				m, err := web.Lookup(w.WatchID)
				if err != nil {
					t.Error(err)
					return
				}
				v, err := m.View()
				if err != nil {
					t.Error(err)
					return
				}
				if change == "archive" {
					err = web.Archive(w.WatchID, v.Revision)
				} else {
					v.Config.Search.Query = "switch"
					_, err = m.Update(v.Config, v.Revision)
				}
				if err != nil {
					t.Error(err)
				}
			}
			worked, err := sc.CheckDue(context.Background())
			if !worked || !errors.Is(err, store.ErrSettingsChanged) {
				t.Fatal(worked, err)
			}
			st, err := w.Status()
			if err != nil || st.Products != 0 || st.Checking || st.LastError != "" || st.LastResult != nil {
				t.Fatalf("stale results saved: %+v %v", st, err)
			}
		})
	}
}

func priceProducts() []marktplaats.Product {
	products := []marktplaats.Product{}
	for i, price := range []int64{10000, 11000, 12000, 13000, 14000, 999999} {
		products = append(products, marktplaats.Product{ID: fmt.Sprintf("m%d", i), Title: "Mac mini M2 256GB gebruikt", PriceCents: ptr(price), PriceType: "FIXED", URL: fmt.Sprintf("https://www.marktplaats.nl/v/m%d", i)})
	}
	return products
}

type priceSearcher struct {
	search marktplaats.SearchConfig
	calls  int
	err    error
}

func (s *priceSearcher) Search(_ context.Context, search marktplaats.SearchConfig) (marktplaats.SearchResult, error) {
	s.calls++
	s.search = search
	return marktplaats.SearchResult{Products: priceProducts(), Total: 6}, s.err
}

// A price check goes before the watches, searches once without touching any
// watch, and keeps what it found like any other search.
func TestPriceCheckJobRunsFirstWithoutWatchSideEffects(t *testing.T) {
	now := time.Now()
	searcher := &priceSearcher{}
	sc, s := testScraper(t, searcher, &now)
	w := addWatch(t, s, "ps5", true)
	ctx := context.Background()
	id, err := s.StartPriceCheck(ctx, testkit.Admin(t, s.DB), "Mac mini M2", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartPriceCheck(ctx, testkit.Admin(t, s.DB), "Mac mini M4", now); !errors.Is(err, store.ErrPriceCheckBusy) {
		t.Fatal("second price check of the same account accepted", err)
	}
	if worked, err := sc.CheckDue(ctx); worked || err != nil || searcher.calls != 0 {
		t.Fatal("a watch took the slot a price check waits for", worked, err)
	}
	if worked, err := sc.RunPriceCheck(ctx); !worked || err != nil {
		t.Fatal(worked, err)
	}
	if searcher.search.MinPrice != nil || searcher.search.MaxPrice != nil || searcher.search.Limit != 100 || searcher.search.Query != "Mac mini M2" {
		t.Fatalf("biased search: %+v", searcher.search)
	}
	check, err := s.GetPriceCheck(ctx, testkit.Admin(t, s.DB), id, now)
	if err != nil || check.Status != "done" {
		t.Fatal(check, err)
	}
	var result deals.PriceCheck
	if err := json.Unmarshal(check.Result, &result); err != nil || len(result.Groups) != 1 || result.Query != "Mac mini M2" {
		t.Fatalf("bad result: %s %v", check.Result, err)
	}
	if _, err := s.GetPriceCheck(ctx, "0192f3a4-0000-7000-8000-000000000001", id, now); !errors.Is(err, store.ErrPriceCheckNotFound) {
		t.Fatal("another account read the price check", err)
	}
	listings, err := s.Mongo.FindListings(ctx, []string{"m0"})
	if err != nil || len(listings) != 1 {
		t.Fatal("price check listings not kept", listings, err)
	}
	if st, _ := w.Status(); st.Products != 0 || st.LastResult != nil {
		t.Fatalf("price check changed a watch: %+v", st)
	}
	// The price check used the request slot; the watch is next.
	if worked, _ := sc.CheckDue(ctx); worked {
		t.Fatal("watch searched in the same slot")
	}
	now = now.Add(store.SharedRequestGap)
	if worked, err := sc.CheckDue(ctx); !worked || err != nil {
		t.Fatal("watch not checked after the price check", err)
	}
}

// A failed price check fails the job and makes the scraper wait.
func TestPriceCheckSourceFailurePersists(t *testing.T) {
	for _, failure := range []error{&marktplaats.RequestError{Message: "limited", RetryAfter: 10 * time.Minute}, &marktplaats.RequestError{Message: "blocked", Stop: true}, errors.New("unexpected")} {
		t.Run(failure.Error(), func(t *testing.T) {
			now := time.Now()
			sc, s := testScraper(t, &priceSearcher{err: failure}, &now)
			ctx := context.Background()
			id, err := s.StartPriceCheck(ctx, testkit.Admin(t, s.DB), "Mac mini M2", now)
			if err != nil {
				t.Fatal(err)
			}
			if worked, err := sc.RunPriceCheck(ctx); !worked || err == nil {
				t.Fatal("failure not reported", worked, err)
			}
			check, err := s.GetPriceCheck(ctx, testkit.Admin(t, s.DB), id, now)
			if err != nil || check.Status != "failed" || check.Error != priceCheckFailed {
				t.Fatal(check, err)
			}
			shared, err := s.SharedStatus()
			if err != nil {
				t.Fatal(err)
			}
			// Any account can start a price check, so a failed one never
			// stops the scraper: it waits, at least five minutes.
			wait := 4 * time.Minute
			if failure.Error() == "limited" {
				wait = 9 * time.Minute
			}
			if shared.BlockedReason != "" || shared.NextRequestMS < now.Add(wait).UnixMilli() {
				t.Fatal("price check failure stopped the scraper or did not back off", shared)
			}
		})
	}
}

// A price check that no scraper picked up in time fails, so the page stops
// waiting, and no scraper starts it any more.
func TestPriceCheckThatWaitsTooLongFails(t *testing.T) {
	now := time.Now()
	searcher := &priceSearcher{}
	sc, s := testScraper(t, searcher, &now)
	ctx := context.Background()
	id, err := s.StartPriceCheck(ctx, testkit.Admin(t, s.DB), "Mac mini M2", now.Add(-store.PriceCheckTimeout))
	if err != nil {
		t.Fatal(err)
	}
	if worked, err := sc.RunPriceCheck(ctx); worked || err != nil || searcher.calls != 0 {
		t.Fatal("old price check started", worked, err)
	}
	check, err := s.GetPriceCheck(ctx, testkit.Admin(t, s.DB), id, now)
	if err != nil || check.Status != "failed" || check.Error == "" {
		t.Fatal(check, err)
	}
	// A new one may start now.
	if _, err := s.StartPriceCheck(ctx, testkit.Admin(t, s.DB), "Mac mini M2", now); err != nil {
		t.Fatal(err)
	}
}

// Run checks due watches and stops when its context ends.
func TestScraperRunsUntilStopped(t *testing.T) {
	searcher := &querySearcher{}
	s := testStore(t)
	addWatch(t, s, "ps5", true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sc := &Scraper{Store: asScraper(t, s).ForWatch(""), Searcher: searcher, Idle: 10 * time.Millisecond}
	searcher.during = cancel
	done := make(chan struct{})
	go func() { defer close(done); sc.Run(ctx) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("scraper did not stop")
	}
	if len(searcher.Queries) != 1 {
		t.Fatal(searcher.Queries)
	}
	var locked bool
	if err := s.DB.QueryRow(t.Context(), `SELECT locked_by IS NOT NULL FROM watches`).Scan(&locked); err != nil || locked {
		t.Fatal("watch not let go on shutdown", err)
	}
}

// A watch whose settings cannot be read is set aside with an error, and the
// other watches are checked.
func TestBadWatchDoesNotBlockTheOthers(t *testing.T) {
	now := time.Now()
	searcher := &querySearcher{}
	sc, s := testScraper(t, searcher, &now)
	bad := addWatch(t, s, "bad", true)
	addWatch(t, s, "good", true)
	execSQL(t, s, `UPDATE watches SET extra_params = '{"x": 1}' WHERE id = $1`, bad.WatchID)
	if worked, err := sc.CheckDue(context.Background()); !worked || err == nil || len(searcher.Queries) != 0 {
		t.Fatal("bad watch searched or not reported", worked, err)
	}
	if st, _ := bad.Status(); st.LastError == "" || st.Checking {
		t.Fatalf("bad watch not set aside: %+v", st)
	}
	now = now.Add(store.SharedRequestGap)
	if _, err := sc.CheckDue(context.Background()); err != nil || len(searcher.Queries) != 1 || searcher.Queries[0] != "good" {
		t.Fatal("the other watch was blocked", searcher.Queries, err)
	}
}

// Under a steady stream of price checks, watches still get every other slot.
func TestPriceChecksAndWatchesTakeTurns(t *testing.T) {
	now := time.Now()
	searcher := &priceSearcher{}
	sc, s := testScraper(t, searcher, &now)
	addWatch(t, s, "ps5", true)
	ctx := context.Background()
	start := func() {
		t.Helper()
		if _, err := s.StartPriceCheck(ctx, testkit.Admin(t, s.DB), "Mac mini M2", now); err != nil {
			t.Fatal(err)
		}
	}
	start()
	if worked, err := sc.RunPriceCheck(ctx); !worked || err != nil {
		t.Fatal("price check did not go first", worked, err)
	}
	now = now.Add(store.SharedRequestGap)
	start()
	if worked, err := sc.RunPriceCheck(ctx); worked || err != nil {
		t.Fatal("a second price check went before the due watch", worked, err)
	}
	if worked, err := sc.CheckDue(ctx); !worked || err != nil || searcher.search.Query != "ps5" {
		t.Fatal("the due watch did not get its turn", worked, err, searcher.search.Query)
	}
	now = now.Add(store.SharedRequestGap)
	if worked, err := sc.RunPriceCheck(ctx); !worked || err != nil {
		t.Fatal("the waiting price check did not get the next slot", worked, err)
	}
}

func TestPriceChecksPerHourAreCapped(t *testing.T) {
	now := time.Now()
	_, s := testScraper(t, &priceSearcher{}, &now)
	ctx := context.Background()
	for i := range store.PriceChecksPerHour {
		if _, err := s.StartPriceCheck(ctx, testkit.Admin(t, s.DB), "Mac mini M2", now); err != nil {
			t.Fatal(i, err)
		}
		execSQL(t, s, `UPDATE search_jobs SET status = 'failed', started_at = now(), finished_at = now() WHERE status = 'pending'`)
	}
	if _, err := s.StartPriceCheck(ctx, testkit.Admin(t, s.DB), "Mac mini M2", now); !errors.Is(err, store.ErrPriceCheckLimit) {
		t.Fatal("hourly cap not applied", err)
	}
}

// "Check now" and the schedule take turns, so requested checks cannot keep the
// due watches waiting.
func TestRequestedAndScheduledChecksTakeTurns(t *testing.T) {
	now := time.Now()
	searcher := &querySearcher{}
	sc, s := testScraper(t, searcher, &now)
	addWatch(t, s, "scheduled", true)
	for _, query := range []string{"requested 1", "requested 2"} {
		w := addWatch(t, s, query, false)
		if err := w.RequestCheck(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		if worked, err := sc.CheckDue(context.Background()); !worked || err != nil {
			t.Fatal(worked, err)
		}
		now = now.Add(store.SharedRequestGap)
	}
	if want := []string{"requested 1", "scheduled", "requested 2"}; !slices.Equal(searcher.Queries, want) {
		t.Fatalf("order %v, want %v", searcher.Queries, want)
	}
}

// A price check leaves a seller who objected out of its result, out of what
// it stores and out of the logs.
func TestPriceCheckLeavesOutSellersWhoObjected(t *testing.T) {
	now := time.Now()
	found := priceProducts()
	for i := range found {
		found[i].Seller = marktplaats.Seller{ID: int64(100 + i%2), Name: fmt.Sprintf("seller %d", 100+i%2)}
	}
	var logs bytes.Buffer
	sc, s := testScraper(t, &fakeSearcher{Products: found}, &now)
	sc.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	ctx := context.Background()
	if _, err := s.DB.Exec(ctx, `INSERT INTO skipped_sellers (seller_id) VALUES (101)`); err != nil {
		t.Fatal(err)
	}
	id, err := s.StartPriceCheck(ctx, testkit.Admin(t, s.DB), "Mac mini M2", now)
	if err != nil {
		t.Fatal(err)
	}
	if worked, err := sc.RunPriceCheck(ctx); !worked || err != nil {
		t.Fatal(worked, err)
	}
	check, err := s.GetPriceCheck(ctx, testkit.Admin(t, s.DB), id, now)
	if err != nil || check.Status != "done" {
		t.Fatal(check, err)
	}
	var result deals.PriceCheck
	if err := json.Unmarshal(check.Result, &result); err != nil || result.Fetched != 3 {
		t.Fatalf("result: %s %v", check.Result, err)
	}
	for _, g := range result.Groups {
		for _, item := range g.Items {
			if item.Seller.ID == 101 {
				t.Errorf("the seller who objected is in the result: %+v", item)
			}
		}
	}
	listings, err := s.Mongo.FindListings(ctx, []string{"m0", "m1", "m2", "m3"})
	if err != nil || len(listings) != 2 || listings["m1"].ID != "" || listings["m3"].ID != "" {
		t.Fatalf("stored: %v %v", listings, err)
	}
	if out := logs.String(); strings.Contains(out, "id=m1 ") || strings.Contains(out, "id=m3 ") || !strings.Contains(out, "skipped=3") {
		t.Fatalf("logs: %s", out)
	}
}

package scraper

import (
	"context"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/store"
	"marktplaats-monitor/internal/testkit"
)

// testStore returns a store on fresh databases, without a watch yet: the first
// cycle makes one.
func testStore(t testing.TB) *store.Store {
	t.Helper()
	s, err := store.OpenStore(t.Context(), testkit.Postgres(t), testkit.Mongo(t), store.DefaultScraperID, testkit.Keys(t))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// asScraper is s as a scraper uses it: signed in as the scrapers' role, which
// may touch only what a scraper needs, with only the scrapers' key, never the
// app key (#137). Tests set up and check through s.
func asScraper(t testing.TB, s *store.Store) *store.Store {
	t.Helper()
	pool := testkit.AsRole(t, s.DB, testkit.ScraperRole)
	st, err := store.OpenStore(context.Background(), pool, s.Mongo, s.ScraperID, nil)
	if err != nil {
		t.Fatal(err)
	}
	st.ScraperKey = s.ScraperKey
	setupStores.Store(pool, s)
	return st.ForWatch(s.WatchID)
}

// setupStores holds, per scraper pool, the store a test sets up with: a scraper
// may not make a watch.
var setupStores sync.Map

func setupStore(s *store.Store) *store.Store {
	if setup, ok := setupStores.Load(s.DB); ok {
		return setup.(*store.Store)
	}
	return s
}

// execSQL runs a statement against the store's Postgres database.
func execSQL(t testing.TB, s *store.Store, query string, args ...any) {
	t.Helper()
	if _, err := s.DB.Exec(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func ptr[T any](value T) *T { return &value }

// Existing tests continue to cover the explicitly supported manual-filter mode.
// Price-first defaults and their additional safeguards have their own tests.
func manualTestConfig() config.Config {
	c := config.DefaultConfig()
	c.Search.Discovery = "manual"
	return c
}
func sample(id string, price int64) marktplaats.Product {
	return marktplaats.Product{ID: id, Title: "PS5 disc console", Description: "Working console", URL: "https://www.marktplaats.nl/v/games/" + id, PriceCents: ptr(price), PriceType: "FIXED", City: "Utrecht", CategoryID: 2954}
}

type fakeNotifier struct {
	Calls    int
	Err      error
	Messages []string
}

func (n *fakeNotifier) Send(ctx context.Context, text string) error {
	n.Calls++
	n.Messages = append(n.Messages, text)
	return n.Err
}

type fakeSearcher struct {
	Calls    int
	Products []marktplaats.Product
	Err      error
}

func (s *fakeSearcher) Search(ctx context.Context, c marktplaats.SearchConfig) (marktplaats.SearchResult, error) {
	s.Calls++
	return marktplaats.SearchResult{Products: s.Products, Total: len(s.Products)}, s.Err
}
func noSleep(context.Context, time.Duration) error { return nil }

func dealConfig() config.Config {
	c := config.DefaultConfig()
	c.Notifications.MaxPrice = ptr(marktplaats.Money(25000))
	return c
}
func dealProduct(id string, price int64) marktplaats.Product {
	p := sample(id, price)
	p.Title = "PS5 Slim Disc 1TB"
	return p
}
func mustDeals(t *testing.T, s *store.Store, cfg config.Config, now time.Time, filter string) store.DealsView {
	t.Helper()
	d, err := s.Deals(context.Background(), cfg, now, filter, 0, 100, i18n.EN)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// cycle checks the runner's watch with the runner's settings, as a scraper
// does: it makes a watch of the test admin from them when there is none yet,
// claims the watch (so this scraper's request slot and the watch's schedule
// apply, also when it is paused), runs the check and lets the watch go.
func cycle(ctx context.Context, r *Runner) (store.CollectionResult, error) {
	if r.Store.WatchID == "" {
		setup := setupStore(r.Store)
		admin, err := testkit.AdminID(ctx, setup.DB)
		if err != nil {
			return store.CollectionResult{}, err
		}
		if r.Store.WatchID, err = setup.CreateWatch(ctx, setup.Queries, r.Config, admin); err != nil {
			return store.CollectionResult{}, err
		}
		// The test reads the watch back through its own store.
		setup.WatchID = r.Store.WatchID
	}
	// The test's clock is the line's too (Store.Clock).
	r.Store.Clock = r.now
	claim, err := r.Store.ClaimWatch(ctx, r.now(), store.ClaimOptions{Only: r.Store.WatchID})
	if err != nil {
		return store.CollectionResult{}, err
	}
	defer r.Store.FinishWatch(context.WithoutCancel(ctx), claim)
	r.Claim = claim
	return r.Cycle(ctx)
}

// sendAlerts sends the watch's queued alerts, as the web app does.
func sendAlerts(t *testing.T, s *store.Store, c config.Config, n notify.Notifier, now time.Time) {
	t.Helper()
	sender := &monitor.Sender{Now: func() time.Time { return now }, Sleep: noSleep}
	if err := sender.Flush(context.Background(), s, c, 0, n); err != nil {
		t.Fatal(err)
	}
}

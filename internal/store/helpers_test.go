package store

import (
	"context"
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/testkit"
)

// testStore returns a store on fresh databases, without a watch yet: the first
// mustRecord or ensureWatch makes one.
func testStore(t testing.TB) *Store {
	t.Helper()
	s, err := OpenStore(t.Context(), testkit.Postgres(t), testkit.Mongo(t), DefaultScraperID, testkit.Keys(t))
	if err != nil {
		t.Fatal(err)
	}
	// Most tests compare the texts they queued; the disclosure line (#83)
	// has its own tests, which switch it back on.
	s.BuyerLimits.Disclosure = DisclosureOff
	return s
}

// reopen returns a new store for the same watch, as after a restart.
func reopen(t testing.TB, s *Store) *Store {
	t.Helper()
	again, err := OpenStore(t.Context(), s.DB, s.Mongo, s.ScraperID, s.Keys)
	if err != nil {
		t.Fatal(err)
	}
	again.BuyerLimits = s.BuyerLimits
	return again.ForWatch(s.WatchID)
}

// newWatch creates another watch of the test admin, with cfg, and returns its
// store.
func newWatch(t testing.TB, s *Store, cfg config.Config) *Store {
	t.Helper()
	id, err := s.CreateWatch(t.Context(), s.Queries, cfg, testkit.Admin(t, s.DB))
	if err != nil {
		t.Fatal(err)
	}
	return s.ForWatch(id)
}

// ensureWatch gives a store without a watch one, with cfg.
func ensureWatch(t testing.TB, s *Store, cfg config.Config) {
	t.Helper()
	if s.WatchID == "" {
		s.WatchID = newWatch(t, s, cfg).WatchID
	}
}

// execSQL runs a statement against the store's Postgres database.
func execSQL(t testing.TB, s *Store, query string, args ...any) {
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
func mustRecord(t *testing.T, s *Store, p []marktplaats.Product, c config.Config, now time.Time) CollectionResult {
	t.Helper()
	ensureWatch(t, s, c)
	result, err := s.Record(context.Background(), p, c, now)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func scamProduct(description string) marktplaats.Product {
	p := dealProduct("m1", 30000)
	p.Description = description
	p.Seller = marktplaats.Seller{ID: 7, Name: "Jan"}
	p.Delivery = "Ophalen of Verzenden"
	return p
}

// buyerAdmin makes an account an admin with the AI buyer on (#83).
func buyerAdmin(t testing.TB, s *Store, account string) {
	t.Helper()
	execSQL(t, s, `UPDATE users SET role = 'admin' WHERE id = $1`, account)
	testkit.EnableBuyer(t, s.DB, account)
}

// testNetwork is the network the tests ask from (#109).
const testNetwork = "203.0.113.0/24"

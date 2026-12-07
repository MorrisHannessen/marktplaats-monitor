package store

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/products"
	"marktplaats-monitor/internal/scam"
)

func sellerProduct(id string, seller int64, name string) marktplaats.Product {
	p := sample(id, 30000)
	p.Seller = marktplaats.Seller{ID: seller, Name: name}
	return p
}

// saveDeal marks a listing of the store's watch as a saved deal.
func saveDeal(t *testing.T, s *Store, item string, at time.Time) {
	t.Helper()
	execSQL(t, s, `INSERT INTO watch_deals (watch_id, search_key, item_id, first_seen_at, last_seen_at, saved_at, saved_reason)
		VALUES ($1, $2, $3, $4, $4, $4, 'test') ON CONFLICT (watch_id, search_key, item_id) DO UPDATE SET saved_at = $4, saved_reason = 'test'`,
		s.WatchID, manualTestConfig().Search.Key(), item, at)
}

func aiCheck(t *testing.T, s *Store, item string, at time.Time) {
	t.Helper()
	execSQL(t, s, `INSERT INTO ai_checks (item_id, percent, verdict, summary, reasons, odd_details, ai_written, complete, model, checked_at)
		VALUES ($1, 10, 'looks_normal', '', '{}', '{}', false, true, 'test', $2)`, item, at)
}

// priceCheckJob adds a finished price check, created at, whose result shows
// a listing of seller.
func priceCheckJob(t *testing.T, s *Store, seller int64, at time.Time) {
	t.Helper()
	result := fmt.Sprintf(`{"query": "ps5", "groups": [{"label": "PS5", "items": [{"id": "m%d", "seller": {"id": %d, "name": "x"}}]}]}`, seller, seller)
	execSQL(t, s, `INSERT INTO search_jobs (query, status, result, created_at, started_at, finished_at) VALUES ('ps5', 'done', $1, $2, $2, $2)`, result, at)
}

func countRows(t *testing.T, s *Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRow(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func storedListings(t *testing.T, s *Store, ids ...string) []string {
	t.Helper()
	found, err := s.Mongo.FindListings(t.Context(), ids)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, id := range ids {
		if _, ok := found[id]; ok {
			out = append(out, id)
		}
	}
	return out
}

func sellerStored(t *testing.T, s *Store, id int64) bool {
	t.Helper()
	name, err := s.Mongo.SellerName(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return name != ""
}

func TestPruneListingsKeepsRecentListingsAndSavedDealsForAYear(t *testing.T) {
	s := testStore(t)
	cfg := manualTestConfig()
	now := time.Now().UTC().Truncate(time.Millisecond)
	old := now.Add(-ListingRetention - 24*time.Hour)
	veryOld := now.Add(-SavedDealRetention - 24*time.Hour)
	mustRecord(t, s, []marktplaats.Product{sellerProduct("m4", 14, "Dirk")}, cfg, veryOld)
	mustRecord(t, s, []marktplaats.Product{sellerProduct("m1", 11, "Anna"), sellerProduct("m2", 12, "Bert")}, cfg, old)
	mustRecord(t, s, []marktplaats.Product{sellerProduct("m3", 13, "Cas")}, cfg, now.Add(-24*time.Hour))
	saveDeal(t, s, "m2", old)
	saveDeal(t, s, "m4", veryOld)
	aiCheck(t, s, "m1", old)
	aiCheck(t, s, "m2", old)
	aiCheck(t, s, "m3", now)
	priceCheckJob(t, s, 11, now.Add(-PriceCheckRetention-time.Hour))
	priceCheckJob(t, s, 13, now.Add(-time.Hour))

	pruned, err := s.PruneListings(t.Context(), now)
	if err != nil {
		t.Fatal(err)
	}
	if pruned.Listings != 2 || pruned.Sellers != 2 || pruned.WatchListings != 2 || pruned.Checks != 1 || pruned.Kept != 1 || pruned.SearchJobs != 1 {
		t.Fatalf("pruned %+v, want m1 and the deal saved over a year ago (m4) with their sellers, watch rows and check, one price check, and m2 kept", pruned)
	}
	if got := storedListings(t, s, "m1", "m2", "m3", "m4"); !slices.Equal(got, []string{"m2", "m3"}) {
		t.Errorf("listings left: %v", got)
	}
	if sellerStored(t, s, 11) || !sellerStored(t, s, 12) || !sellerStored(t, s, 13) || sellerStored(t, s, 14) {
		t.Errorf("sellers left: Anna %v, Bert (saved deal) %v, Cas (recent) %v, Dirk (saved, not seen for over a year) %v",
			sellerStored(t, s, 11), sellerStored(t, s, 12), sellerStored(t, s, 13), sellerStored(t, s, 14))
	}
	if n := countRows(t, s, `SELECT count(*) FROM watch_listings WHERE item_id IN ('m1', 'm4')`); n != 0 {
		t.Errorf("m1 and m4 still have %d watch rows", n)
	}
	if n := countRows(t, s, `SELECT count(*) FROM watch_deals WHERE saved_at IS NOT NULL`); n != 1 {
		t.Errorf("%d saved deals left, want only m2", n)
	}
	if n := countRows(t, s, `SELECT count(*) FROM ai_checks WHERE item_id IN ('m2', 'm3')`); n != 2 || countRows(t, s, `SELECT count(*) FROM ai_checks`) != 2 {
		t.Errorf("AI checks left: want only m2's and m3's")
	}
	if n := countRows(t, s, `SELECT count(*) FROM search_jobs`); n != 1 {
		t.Errorf("%d price checks left, want the recent one", n)
	}

	again, err := s.PruneListings(t.Context(), now)
	if err != nil || again.Listings != 0 || again.Sellers != 0 || again.WatchListings != 0 || again.Kept != 1 || again.SearchJobs != 0 {
		t.Fatalf("second run: %+v, %v", again, err)
	}
	// A listing seen again before the run is not old any more.
	mustRecord(t, s, []marktplaats.Product{sellerProduct("m1", 11, "Anna")}, cfg, now)
	if pruned, err = s.PruneListings(t.Context(), now); err != nil || pruned.Listings != 0 {
		t.Fatalf("after m1 came back: %+v, %v", pruned, err)
	}
	// A year after a watch last saw it, the saved deal goes too.
	later := old.Add(SavedDealRetention + time.Hour)
	if pruned, err = s.PruneListings(t.Context(), later); err != nil || pruned.Kept != 0 {
		t.Fatalf("a year later: %+v, %v", pruned, err)
	}
	if got := storedListings(t, s, "m2"); len(got) != 0 || sellerStored(t, s, 12) || countRows(t, s, `SELECT count(*) FROM watch_deals WHERE item_id = 'm2'`) != 0 {
		t.Errorf("the saved deal is still there a year later: %v", got)
	}
}

func TestForgetSellerDeletesEverythingAndSkipsThem(t *testing.T) {
	s := testStore(t)
	cfg := manualTestConfig()
	now := time.Now().UTC().Truncate(time.Millisecond)
	mustRecord(t, s, []marktplaats.Product{sellerProduct("m10", 21, "Piet"), sellerProduct("m11", 21, "Piet"), sellerProduct("m12", 22, "Joke")}, cfg, now)
	saveDeal(t, s, "m11", now)
	aiCheck(t, s, "m10", now)
	execSQL(t, s, `INSERT INTO listing_photos (item_id, dhash, seller_id, seen_at) VALUES ('m10', 1, 21, $1), ('m9', 2, 21, $1), ('m12', 3, 22, $1)`, now)
	execSQL(t, s, `INSERT INTO photo_checks (item_id, photos_checked, matched_item_ids, checked_at) VALUES ('m12', 1, '{m10,m8}', $1)`, now)
	execSQL(t, s, `INSERT INTO seller_messages (watch_id, watch_revision, item_id, title, url, body, expires_at) VALUES ($1, 1, 'm10', 'PS5', 'https://www.marktplaats.nl/v/m10', 'Hoi', $2)`, s.WatchID, now.Add(time.Hour))
	priceCheckJob(t, s, 21, now)
	priceCheckJob(t, s, 22, now)
	// Piet's "Bieden" listing without an amount, in a check that shows Joke's too.
	execSQL(t, s, `INSERT INTO search_jobs (query, status, result, created_at, started_at, finished_at) VALUES ('ps5', 'done', $1, $2, $2, $2)`,
		`{"query": "ps5", "groups": [{"label": "PS5", "items": [{"id": "m12", "seller": {"id": 22, "name": "Joke"}}], "unpriced": [{"id": "m11", "seller": {"id": 21, "name": "Piet"}}]}]}`, now)
	if _, err := s.Mongo.InsertSearch(t.Context(), products.Search{WatchID: s.WatchID, ScraperID: "test", FetchedAt: now, ItemIDs: []string{"m10", "m12", "m11"}}); err != nil {
		t.Fatal(err)
	}

	for _, input := range []string{"21", " https://www.marktplaats.nl/u/piet/21/ ", "https://link.marktplaats.nl/u/piet/21/", "https://MARKTPLAATS.NL./u/piet/21",
		"https://www.marktplaats.nl/v/spelcomputers-en-games/games-playstation-5/m10-ps5-slim", "m11", "m9"} {
		if id, err := s.ResolveSeller(t.Context(), input); err != nil || id != 21 {
			t.Errorf("ResolveSeller(%q) = %d, %v", input, id, err)
		}
	}
	for _, input := range []string{"", "Piet", "-3", "https://example.com/u/piet/21/", "https://evilmarktplaats.nl/u/piet/21/",
		"https://marktplaats.nl.example.com/u/piet/21/", "https://www.marktplaats.nl/q/ps5/", "m404"} {
		if id, err := s.ResolveSeller(t.Context(), input); err == nil {
			t.Errorf("ResolveSeller(%q) = %d, want an error", input, id)
		}
	}

	want := func(forgot Forgot) {
		t.Helper()
		if forgot.Name != "Piet" || forgot.Mongo.Listings != 2 || !forgot.Mongo.Seller || forgot.Mongo.Searches != 1 || forgot.WatchListings != 2 ||
			forgot.Checks != 4 || forgot.PhotoMatches != 1 || forgot.SearchJobs != 2 || forgot.AlreadySkipped {
			t.Fatalf("forgot %+v", forgot)
		}
	}
	// A dry run says what would go, and changes nothing.
	dry, err := s.ForgetSeller(t.Context(), 21, now, true)
	if err != nil {
		t.Fatal(err)
	}
	want(dry)
	if got := storedListings(t, s, "m10", "m11"); len(got) != 2 || !sellerStored(t, s, 21) ||
		countRows(t, s, `SELECT count(*) FROM skipped_sellers`) != 0 || countRows(t, s, `SELECT count(*) FROM seller_messages`) != 1 ||
		countRows(t, s, `SELECT count(*) FROM search_jobs`) != 3 || countRows(t, s, `SELECT count(*) FROM watch_listings`) != 3 {
		t.Fatal("the dry run deleted something")
	}

	forgot, err := s.ForgetSeller(t.Context(), 21, now, false)
	if err != nil {
		t.Fatal(err)
	}
	want(forgot)
	if got := storedListings(t, s, "m10", "m11", "m12"); !slices.Equal(got, []string{"m12"}) {
		t.Errorf("listings left: %v", got)
	}
	if sellerStored(t, s, 21) || !sellerStored(t, s, 22) {
		t.Error("the wrong seller was deleted")
	}
	for query, want := range map[string]int{
		`SELECT count(*) FROM watch_listings WHERE item_id IN ('m10', 'm11')`: 0,
		`SELECT count(*) FROM watch_deals WHERE item_id = 'm11'`:              0, // saved, but they objected
		`SELECT count(*) FROM ai_checks`:                                      0,
		`SELECT count(*) FROM seller_messages`:                                0,
		`SELECT count(*) FROM listing_photos`:                                 1, // only Joke's
		`SELECT count(*) FROM photo_checks WHERE matched_item_ids = '{m8}'`:   1,
		`SELECT count(*) FROM search_jobs`:                                    1, // only the one showing Joke
		`SELECT count(*) FROM skipped_sellers WHERE seller_id = 21`:           1,
	} {
		if n := countRows(t, s, query); n != want {
			t.Errorf("%s: %d, want %d", query, n, want)
		}
	}
	searches, err := s.Mongo.FindSearches(t.Context(), s.WatchID, 10)
	if err != nil || len(searches) != 1 || !slices.Equal(searches[0].ItemIDs, []string{"m12"}) {
		t.Errorf("search log: %+v, %v", searches, err)
	}

	kept, err := s.WithoutSkippedSellers(t.Context(), []marktplaats.Product{sellerProduct("m13", 21, "Piet"), sellerProduct("m12", 22, "Joke"), sample("m14", 100)})
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, p := range kept {
		ids = append(ids, p.ID)
	}
	if !slices.Equal(ids, []string{"m12", "m14"}) {
		t.Errorf("after the skip list: %v", ids)
	}
	again, err := s.ForgetSeller(t.Context(), 21, now, true)
	if err != nil || again.Mongo.Listings != 0 || again.WatchListings != 0 || again.Name != "" || !again.AlreadySkipped {
		t.Fatalf("forgetting again: %+v, %v", again, err)
	}
}

// A scam check that started before forget-seller doesn't write the seller's
// data back afterwards.
func TestChecksOfSkippedSellersAreNotSaved(t *testing.T) {
	s := testStore(t)
	cfg := manualTestConfig()
	now := time.Now().UTC().Truncate(time.Millisecond)
	piet, joke := sellerProduct("m20", 31, "Piet"), sellerProduct("m21", 32, "Joke")
	mustRecord(t, s, []marktplaats.Product{piet, joke}, cfg, now)
	if _, err := s.ForgetSeller(t.Context(), 31, now, false); err != nil {
		t.Fatal(err)
	}
	for _, p := range []marktplaats.Product{piet, joke} {
		if _, err := s.MatchPhotos(t.Context(), p, []uint64{uint64(p.Seller.ID)}, now); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveListingCheck(t.Context(), p, marktplaats.ListingCheck{CheckedMS: now.UnixMilli(), PhotosChecked: 1}); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveAICheck(t.Context(), p, scam.AICheck{Percent: 5, Verdict: "looks_normal", Complete: true, Model: "test", CheckedMS: now.UnixMilli()}); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveSellerCheck(t.Context(), p.Seller.ID, marktplaats.SellerCheck{Reviews: 3, CheckedMS: now.UnixMilli()}); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"listing_photos", "photo_checks", "ai_checks"} {
		if n := countRows(t, s, `SELECT count(*) FROM `+table+` WHERE item_id = 'm20'`); n != 0 {
			t.Errorf("%s has %d rows of the seller who objected", table, n)
		}
		if n := countRows(t, s, `SELECT count(*) FROM `+table+` WHERE item_id = 'm21'`); n != 1 {
			t.Errorf("%s has %d rows of the other seller, want 1", table, n)
		}
	}
	if got := storedListings(t, s, "m20"); len(got) != 0 || sellerStored(t, s, 31) {
		t.Error("the checks brought the listing or the seller back")
	}
}

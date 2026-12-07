//go:build integration

package products

import (
	"context"
	"errors"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// These tests need a MongoDB user that can create and drop databases, such as
// the root user of the Compose stack published with compose.dev.yaml:
//
//	TEST_MONGO_URL='mongodb://root:...@127.0.0.1:27017/?authSource=admin' \
//	go test -tags=integration ./internal/products
//
// Each test uses its own database and drops it afterwards.

func testMongoURL(t *testing.T) string {
	t.Helper()
	uri := os.Getenv("TEST_MONGO_URL")
	if uri == "" {
		skipWithoutDatabase(t, "set TEST_MONGO_URL to run")
	}
	return uri
}

// connect uses the same client options as the app (src/databases.go).
func connect(t *testing.T, uri string) *mongo.Client {
	t.Helper()
	client, err := mongo.Connect(options.Client().ApplyURI(uri).SetServerAPIOptions(options.ServerAPI(options.ServerAPIVersion1)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := client.Disconnect(ctx); err != nil {
			t.Errorf("disconnect: %v", err)
		}
	})
	return client
}

func newTestStore(t *testing.T) *Store {
	t.Helper()
	store := newEmptyStore(t)
	if err := store.EnsureSchema(t.Context()); err != nil {
		t.Fatalf("EnsureSchema() error = %v", err)
	}
	return store
}

// newEmptyStore returns a Store on a new database that EnsureSchema has not
// set up yet.
func newEmptyStore(t *testing.T) *Store {
	t.Helper()
	client := connect(t, testMongoURL(t))
	db := client.Database("products_test_" + bson.NewObjectID().Hex())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := db.Drop(ctx); err != nil {
			t.Errorf("drop test database: %v", err)
		}
	})
	return New(db)
}

func ptr[T any](v T) *T { return &v }

func testListing(id string, priceCents *int64) SeenListing {
	return SeenListing{ID: id, Title: "Fiets", URL: "https://www.marktplaats.nl/v/" + id, PriceCents: priceCents, PriceType: "FIXED"}
}

func findListing(t *testing.T, s *Store, id string) Listing {
	t.Helper()
	found, err := s.FindListings(t.Context(), []string{id})
	if err != nil {
		t.Fatalf("FindListings() error = %v", err)
	}
	listing, ok := found[id]
	if !ok {
		t.Fatalf("listing %s not stored", id)
	}
	return listing
}

func price(l Listing) int64 {
	if l.PriceCents == nil {
		return -1
	}
	return *l.PriceCents
}

func TestEnsureSchema(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	if err := s.EnsureSchema(t.Context()); err != nil {
		t.Fatalf("second EnsureSchema() error = %v", err)
	}
	want := map[string][]string{
		listingsCollection: {"_id_", "last_seen_at_1", "seller_id_1"},
		sellersCollection:  {"_id_", "last_seen_at_1"},
		searchesCollection: {"_id_", "watch_id_1_fetched_at_-1", searchTTLIndex},
	}
	for collection, names := range want {
		indexes := listIndexes(t, s.db.Collection(collection))
		if len(indexes) != len(names) {
			t.Errorf("%s: indexes %v, want exactly %v", collection, indexes, names)
		}
		for _, name := range names {
			if _, ok := indexes[name]; !ok {
				t.Errorf("%s: index %s missing, have %v", collection, name, indexes)
			}
		}
		if level := collectionOption(t, s, collection, "validationLevel"); level != validationLevel {
			t.Errorf("%s: validationLevel = %v, want %s", collection, level, validationLevel)
		}
	}
	if got := ttlSeconds(t, s); got != int64(DefaultSearchRetention/time.Second) {
		t.Errorf("TTL = %ds, want %ds", got, int64(DefaultSearchRetention/time.Second))
	}

	s = New(s.db, WithSearchRetention(7*24*time.Hour))
	if err := s.EnsureSchema(t.Context()); err != nil {
		t.Fatalf("EnsureSchema() with a new retention error = %v", err)
	}
	if got := ttlSeconds(t, s); got != int64(7*24*time.Hour/time.Second) {
		t.Errorf("TTL after change = %ds, want %ds", got, int64(7*24*time.Hour/time.Second))
	}
}

// TestEnsureSchemaConcurrentFirstStart runs several migrate processes on an
// empty database at once, as two deploys started together would.
func TestEnsureSchemaConcurrentFirstStart(t *testing.T) {
	t.Parallel()
	for round := range 5 {
		s := newEmptyStore(t)
		var wg sync.WaitGroup
		errs := make(chan error, 8)
		for range 8 {
			wg.Go(func() { errs <- s.EnsureSchema(t.Context()) })
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("round %d: EnsureSchema() error = %v", round, err)
			}
		}
		if got := storedVersion(t, s); got != collectionsVersion {
			t.Fatalf("round %d: stored version = %d, want %d", round, got, collectionsVersion)
		}
	}
}

func TestEnsureSchemaRestoresValidator(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	invalid := func(id string) bson.D { return bson.D{{Key: "_id", Value: id}} } // no required fields
	if err := s.db.RunCommand(t.Context(), bson.D{{Key: "collMod", Value: listingsCollection}, {Key: "validator", Value: bson.D{}}}).Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.listings().InsertOne(t.Context(), invalid("m1")); err != nil {
		t.Fatalf("without a validator the insert should work: %v", err)
	}
	if err := s.EnsureSchema(t.Context()); err != nil {
		t.Fatalf("EnsureSchema() error = %v", err)
	}
	if _, err := s.listings().InsertOne(t.Context(), invalid("m2")); !hasErrorCode(err, 121) {
		t.Fatalf("InsertOne() error = %v, want the restored validator to reject the document", err)
	}
}

// TestCheckSchema is the startup check of the app: it needs migrate to have
// set up this build's collections, and accepts a newer setup.
func TestCheckSchema(t *testing.T) {
	t.Parallel()
	s := newEmptyStore(t)
	versions, err := s.CheckSchema(t.Context())
	if !errors.Is(err, ErrSchemaOutdated) || versions != (SchemaVersions{Database: 0, Code: collectionsVersion}) {
		t.Fatalf("CheckSchema() before migrate = %+v, %v; want version 0 and ErrSchemaOutdated", versions, err)
	}
	if err := s.EnsureSchema(t.Context()); err != nil {
		t.Fatalf("EnsureSchema() error = %v", err)
	}
	if versions, err = s.CheckSchema(t.Context()); err != nil || versions.Database != collectionsVersion {
		t.Fatalf("CheckSchema() after migrate = %+v, %v; want version %d", versions, err, collectionsVersion)
	}
	older := collectionsVersion - 1
	setStoredVersion(t, s, older)
	if _, err = s.CheckSchema(t.Context()); !errors.Is(err, ErrSchemaOutdated) {
		t.Fatalf("CheckSchema() on version %d = %v, want ErrSchemaOutdated", older, err)
	}
	newer := collectionsVersion + 1
	setStoredVersion(t, s, newer)
	if versions, err = s.CheckSchema(t.Context()); err != nil || versions.Database != newer {
		t.Fatalf("CheckSchema() on version %d = %+v, %v; want it accepted", newer, versions, err)
	}
}

func setStoredVersion(t *testing.T, s *Store, version int) {
	t.Helper()
	if _, err := s.db.Collection(schemaCollection).UpdateOne(t.Context(), bson.D{{Key: "_id", Value: "collections"}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "version", Value: version}}}}); err != nil {
		t.Fatal(err)
	}
}

// TestEnsureSchemaLeavesNewerVersion stands in for the migrate run of an
// older build after a newer one changed the setup: it must not revert it.
func TestEnsureSchemaLeavesNewerVersion(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	if got := storedVersion(t, s); got != collectionsVersion {
		t.Fatalf("stored version = %d, want %d", got, collectionsVersion)
	}
	newer := collectionsVersion + 1
	setStoredVersion(t, s, newer)
	// The "newer" setup: no listings validator and a one-hour TTL.
	if err := s.db.RunCommand(t.Context(), bson.D{{Key: "collMod", Value: listingsCollection}, {Key: "validator", Value: bson.D{}}}).Err(); err != nil {
		t.Fatal(err)
	}
	if err := s.db.RunCommand(t.Context(), bson.D{{Key: "collMod", Value: searchesCollection},
		{Key: "index", Value: bson.D{{Key: "name", Value: searchTTLIndex}, {Key: "expireAfterSeconds", Value: 3600}}}}).Err(); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureSchema(t.Context()); err != nil {
		t.Fatalf("EnsureSchema() error = %v", err)
	}
	if _, err := s.listings().InsertOne(t.Context(), bson.D{{Key: "_id", Value: "m1"}}); err != nil {
		t.Errorf("the older version restored its listings validator: %v", err)
	}
	if got := ttlSeconds(t, s); got != 3600 {
		t.Errorf("TTL = %ds, want the newer version's 3600s kept", got)
	}
	if got := storedVersion(t, s); got != newer {
		t.Errorf("stored version = %d, want %d kept", got, newer)
	}
}

func storedVersion(t *testing.T, s *Store) int {
	t.Helper()
	version, err := s.storedCollectionsVersion(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return version
}

func TestEnsureSchemaValidators(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	now := time.Now()
	watch := testUUID(t)
	// search is a valid search without its owner, plus fields.
	search := func(fields ...bson.E) bson.D {
		d := bson.D{{Key: "schema_version", Value: 1}, {Key: "fetched_at", Value: now}, {Key: "total", Value: 0}, {Key: "item_ids", Value: bson.A{}}}
		for _, f := range fields {
			if i := slices.IndexFunc(d, func(e bson.E) bool { return e.Key == f.Key }); i >= 0 {
				d[i] = f
			} else {
				d = append(d, f)
			}
		}
		return d
	}
	tests := []struct {
		name       string
		collection string
		doc        bson.D
	}{
		{"listing without title", listingsCollection, bson.D{{Key: "_id", Value: "m1"}, {Key: "schema_version", Value: 1}, {Key: "url", Value: "u"}, {Key: "price_type", Value: "FIXED"}, {Key: "first_seen_at", Value: now}, {Key: "last_seen_at", Value: now}}},
		{"listing with a bad item ID", listingsCollection, bson.D{{Key: "_id", Value: "x1"}, {Key: "schema_version", Value: 1}, {Key: "title", Value: "t"}, {Key: "url", Value: "u"}, {Key: "price_type", Value: "FIXED"}, {Key: "first_seen_at", Value: now}, {Key: "last_seen_at", Value: now}}},
		{"listing with seller ID 0", listingsCollection, bson.D{{Key: "_id", Value: "m1"}, {Key: "schema_version", Value: 1}, {Key: "title", Value: "t"}, {Key: "url", Value: "u"}, {Key: "price_type", Value: "FIXED"}, {Key: "seller_id", Value: int64(0)}, {Key: "first_seen_at", Value: now}, {Key: "last_seen_at", Value: now}}},
		{"listing details without checked_at", listingsCollection, bson.D{{Key: "_id", Value: "m1"}, {Key: "schema_version", Value: 1}, {Key: "title", Value: "t"}, {Key: "url", Value: "u"}, {Key: "price_type", Value: "FIXED"}, {Key: "details", Value: bson.D{{Key: "description", Value: "d"}}}, {Key: "first_seen_at", Value: now}, {Key: "last_seen_at", Value: now}}},
		{"seller with ID 0", sellersCollection, bson.D{{Key: "_id", Value: int64(0)}, {Key: "schema_version", Value: 1}, {Key: "name", Value: "n"}, {Key: "first_seen_at", Value: now}, {Key: "last_seen_at", Value: now}}},
		{"seller profile with a string checked_at", sellersCollection, bson.D{{Key: "_id", Value: int64(1)}, {Key: "schema_version", Value: 1}, {Key: "name", Value: "n"}, {Key: "profile", Value: bson.D{{Key: "checked_at", Value: "today"}}}, {Key: "first_seen_at", Value: now}, {Key: "last_seen_at", Value: now}}},
		{"search with a string fetched_at", searchesCollection, search(field("watch_id", watch), field("fetched_at", "yesterday"))},
		{"search without a watch or job", searchesCollection, search()},
		{"search for both a watch and a job", searchesCollection, search(field("watch_id", watch), field("job_id", watch))},
		{"search with a watch ID that is not a UUID", searchesCollection, search(field("watch_id", "default"))},
		{"search with an upper-case job ID", searchesCollection, search(field("job_id", strings.ToUpper(watch)))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := s.db.Collection(tt.collection).InsertOne(t.Context(), tt.doc)
			if !hasErrorCode(err, 121) { // DocumentValidationFailure
				t.Errorf("InsertOne() error = %v, want a document validation failure", err)
			}
		})
	}
	// The rejections above mean something only if a valid search passes.
	for _, owner := range []string{"watch_id", "job_id"} {
		if _, err := s.searches().InsertOne(t.Context(), search(field(owner, watch))); err != nil {
			t.Errorf("InsertOne(valid search with %s) error = %v", owner, err)
		}
	}
}

func TestUpsertListings(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	t0 := time.Now().UTC().Truncate(time.Millisecond)
	t1, t2, t3 := t0.Add(time.Minute), t0.Add(2*time.Minute), t0.Add(3*time.Minute)
	upsert := func(at time.Time, listing SeenListing) {
		t.Helper()
		if err := s.UpsertListings(t.Context(), at, []SeenListing{listing}); err != nil {
			t.Fatalf("UpsertListings(%v) error = %v", at, err)
		}
	}

	first := testListing("m1", ptr(int64(10000)))
	first.Title = "$title" // would be a field reference inside a pipeline
	first.Attributes = []Attribute{{Key: "delivery", Value: "$$ROOT"}, {Key: "a.b", Value: "1"}, {Key: "a.b", Value: "2"}}
	first.SellerID = ptr(int64(7))
	raw, err := RawFromJSON([]byte(`{"itemId":"m1","title":"$title"}`))
	if err != nil {
		t.Fatal(err)
	}
	first.Raw = raw
	upsert(t0, first)
	got := findListing(t, s, "m1")
	if rawTitle, _ := got.Raw.Lookup("title").StringValueOK(); got.Title != "$title" || !slices.Equal(got.Attributes, first.Attributes) || rawTitle != "$title" {
		t.Errorf("stored title %q, attributes %v, raw %v; want the literal values", got.Title, got.Attributes, got.Raw)
	}
	if got.SellerID == nil || *got.SellerID != 7 {
		t.Errorf("seller_id = %v, want 7", got.SellerID)
	}
	if !got.FirstSeenAt.Equal(t0) || !got.LastSeenAt.Equal(t0) || len(got.PriceHistory) != 1 || got.SchemaVersion != schemaVersion {
		t.Fatalf("after first upsert: %+v", got)
	}

	same := testListing("m1", ptr(int64(10000)))
	same.Title = "Fiets, nu met bel"
	upsert(t1, same)
	got = findListing(t, s, "m1")
	if got.Title != same.Title || !got.FirstSeenAt.Equal(t0) || !got.LastSeenAt.Equal(t1) || len(got.PriceHistory) != 1 {
		t.Fatalf("same price later: title %q first %v last %v history %v", got.Title, got.FirstSeenAt, got.LastSeenAt, got.PriceHistory)
	}
	if got.Raw != nil || got.Attributes != nil || got.SellerID != nil {
		t.Errorf("raw %v attributes %v seller %v, want the newer search to clear them", got.Raw, got.Attributes, got.SellerID)
	}

	if err := s.SetListingDetails(t.Context(), "m1", Details{Description: "Volledige tekst", Views: 12, CheckedAt: t1}); err != nil {
		t.Fatalf("SetListingDetails() error = %v", err)
	}
	cheaper := testListing("m1", ptr(int64(9000)))
	upsert(t2, cheaper)
	upsert(t2, cheaper) // a replay must not add a second entry
	got = findListing(t, s, "m1")
	wantHistory := []PricePoint{{PriceCents: 10000, SeenAt: t0}, {PriceCents: 9000, SeenAt: t2}}
	if !equalHistory(got.PriceHistory, wantHistory) {
		t.Fatalf("history = %v, want %v", got.PriceHistory, wantHistory)
	}
	if got.Details == nil || got.Details.Description != "Volledige tekst" {
		t.Errorf("a search overwrote the listing page details: %+v", got.Details)
	}

	upsert(t1, testListing("m1", ptr(int64(5000)))) // older than what is stored: skipped without an error
	got = findListing(t, s, "m1")
	if price(got) != 9000 || !got.LastSeenAt.Equal(t2) || len(got.PriceHistory) != 2 || !got.FirstSeenAt.Equal(t0) {
		t.Fatalf("stale search changed the listing: price %d first %v last %v history %v", price(got), got.FirstSeenAt, got.LastSeenAt, got.PriceHistory)
	}

	upsert(t3, testListing("m1", nil)) // no price: keep the history
	got = findListing(t, s, "m1")
	if got.PriceCents != nil || len(got.PriceHistory) != 2 {
		t.Fatalf("without a price: price %v history %v", got.PriceCents, got.PriceHistory)
	}
}

// TestUpsertListingsSameTime writes different prices with the same seenAt, as
// two scrapers can within one millisecond: the first write stays and the
// history gains no entry from the repeats.
func TestUpsertListingsSameTime(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	t0 := time.Now().UTC().Truncate(time.Millisecond)
	for _, cents := range []int64{100, 90, 100} {
		if err := s.UpsertListings(t.Context(), t0, []SeenListing{testListing("m1", ptr(cents))}); err != nil {
			t.Fatalf("UpsertListings(%d) error = %v", cents, err)
		}
	}
	got := findListing(t, s, "m1")
	if want := []PricePoint{{PriceCents: 100, SeenAt: t0}}; price(got) != 100 || !equalHistory(got.PriceHistory, want) {
		t.Errorf("price %d history %v, want the first write (100) only", price(got), got.PriceHistory)
	}
}

// TestUpsertListingsLateOlderSearch has the newer search store a listing
// first: the older search that finishes afterwards changes no data, but moves
// first_seen_at back to when the listing was really first seen.
func TestUpsertListingsLateOlderSearch(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	t0 := time.Now().UTC().Truncate(time.Millisecond)
	t1 := t0.Add(time.Minute)
	if err := s.UpsertListings(t.Context(), t1, []SeenListing{testListing("m1", ptr(int64(90)))}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertListings(t.Context(), t0, []SeenListing{testListing("m1", ptr(int64(100)))}); err != nil {
		t.Fatal(err)
	}
	got := findListing(t, s, "m1")
	if price(got) != 90 || !got.FirstSeenAt.Equal(t0) || !got.LastSeenAt.Equal(t1) || len(got.PriceHistory) != 1 {
		t.Errorf("price %d first %v last %v history %v; want 90, first seen %v, last seen %v", price(got), got.FirstSeenAt, got.LastSeenAt, got.PriceHistory, t0, t1)
	}
}

// TestUpsertListingsConcurrentInsert has several scrapers insert the same new
// listing at once; the newest search must win every time.
func TestUpsertListingsConcurrentInsert(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	t0 := time.Now().UTC().Truncate(time.Millisecond)
	const writers = 8
	for round := range 25 {
		id := "m" + strconv.Itoa(1000+round)
		var wg sync.WaitGroup
		errs := make(chan error, writers)
		for w := range writers {
			wg.Go(func() {
				errs <- s.UpsertListings(t.Context(), t0.Add(time.Duration(w)*time.Second), []SeenListing{testListing(id, ptr(int64(100+w)))})
			})
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("round %d: UpsertListings() error = %v", round, err)
			}
		}
		got := findListing(t, s, id)
		if newest := t0.Add((writers - 1) * time.Second); !got.LastSeenAt.Equal(newest) || price(got) != 100+writers-1 {
			t.Fatalf("round %d: stored last_seen_at %v price %d, want the newest search (%v, %d)", round, got.LastSeenAt, price(got), newest, 100+writers-1)
		}
	}
}

// TestUpsertListingsConcurrentInsertWithFailure repeats the concurrent insert
// with a batch that also contains a listing the validator rejects: that
// failure must not cost the batch's other, newer write.
func TestUpsertListingsConcurrentInsertWithFailure(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	t0 := time.Now().UTC().Truncate(time.Millisecond)
	for round := range 25 {
		id := "m" + strconv.Itoa(2000+round)
		var wg sync.WaitGroup
		var newerErr, olderErr error
		wg.Go(func() {
			newerErr = s.UpsertListings(t.Context(), t0.Add(time.Second), []SeenListing{testListing(id, ptr(int64(2))), testListing("x-invalid", nil)})
		})
		wg.Go(func() {
			olderErr = s.UpsertListings(t.Context(), t0, []SeenListing{testListing(id, ptr(int64(1)))})
		})
		wg.Wait()
		var batchErr *BatchError[string]
		if !errors.As(newerErr, &batchErr) || !slices.Equal(batchErr.IDs(), []string{"x-invalid"}) || !hasErrorCode(newerErr, 121) {
			t.Fatalf("round %d: batch with an invalid listing: error = %v, want a BatchError naming x-invalid with the validation failure", round, newerErr)
		}
		if olderErr != nil {
			t.Fatalf("round %d: older writer error = %v", round, olderErr)
		}
		if got := findListing(t, s, id); price(got) != 2 || !got.LastSeenAt.Equal(t0.Add(time.Second)) {
			t.Fatalf("round %d: stored price %d at %v, want the newer write (2)", round, price(got), got.LastSeenAt)
		}
	}
}

// TestUpsertListingsRetryFailures makes the retry of a duplicate write fail,
// which a concurrent writer or the network can do: the BatchError must name
// the retried item, not another item of the batch.
func TestUpsertListingsRetryFailures(t *testing.T) {
	t.Parallel()
	t0 := time.Now().UTC().Truncate(time.Millisecond)
	// prepare stores m2 from a later search, so the batch's m2 write is a
	// duplicate that gets retried.
	prepare := func(t *testing.T) *Store {
		s := newTestStore(t)
		if err := s.UpsertListings(t.Context(), t0.Add(time.Hour), []SeenListing{testListing("m2", ptr(int64(1)))}); err != nil {
			t.Fatal(err)
		}
		return s
	}
	t.Run("retry write fails", func(t *testing.T) {
		t.Parallel()
		s := prepare(t)
		s.hooks.beforeRetry = func(ctx context.Context) {
			// The retry now matches m2, and its pipeline fails on the broken history.
			if _, err := s.listings().UpdateOne(ctx, bson.D{{Key: "_id", Value: "m2"}},
				bson.D{{Key: "$set", Value: bson.D{{Key: "last_seen_at", Value: t0.Add(-time.Hour)}, {Key: "price_history", Value: "broken"}}}},
				options.UpdateOne().SetBypassDocumentValidation(true)); err != nil {
				t.Error(err)
			}
		}
		err := s.UpsertListings(t.Context(), t0, []SeenListing{testListing("m1", ptr(int64(1))), testListing("m2", ptr(int64(2)))})
		var batchErr *BatchError[string]
		if !errors.As(err, &batchErr) || !slices.Equal(batchErr.IDs(), []string{"m2"}) {
			t.Fatalf("UpsertListings() error = %v, want a BatchError naming only m2", err)
		}
		findListing(t, s, "m1")
	})
	t.Run("retry fails as a whole", func(t *testing.T) {
		t.Parallel()
		s := prepare(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s.hooks.beforeRetry = func(context.Context) { cancel() }
		err := s.UpsertListings(ctx, t0, []SeenListing{testListing("x-invalid", nil), testListing("m2", ptr(int64(2)))})
		var batchErr *BatchError[string]
		if !errors.As(err, &batchErr) || !slices.Equal(batchErr.IDs(), []string{"x-invalid", "m2"}) || !errors.Is(err, context.Canceled) {
			t.Fatalf("UpsertListings() error = %v, want a BatchError naming x-invalid and the unconfirmed m2", err)
		}
	})
}

func TestUpsertListingsDuplicateInBatch(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	t0 := time.Now().UTC().Truncate(time.Millisecond)
	if err := s.UpsertListings(t.Context(), t0, []SeenListing{testListing("m1", ptr(int64(100))), testListing("m1", ptr(int64(90)))}); err != nil {
		t.Fatal(err)
	}
	got := findListing(t, s, "m1")
	if want := []PricePoint{{PriceCents: 90, SeenAt: t0}}; !equalHistory(got.PriceHistory, want) || price(got) != 90 {
		t.Errorf("price %d history %v, want only the last occurrence %v", price(got), got.PriceHistory, want)
	}
}

func TestUpsertListingsBatch(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	t0 := time.Now().UTC().Truncate(time.Millisecond)
	if err := s.UpsertListings(t.Context(), t0.Add(time.Hour), []SeenListing{testListing("m1", ptr(int64(100)))}); err != nil {
		t.Fatal(err)
	}
	// One stale listing must not stop the others in the same batch.
	noSeller := testListing("a3", nil)
	noSeller.SellerID = ptr(int64(0))
	if err := s.UpsertListings(t.Context(), t0, []SeenListing{testListing("m1", ptr(int64(1))), testListing("m2", ptr(int64(200))), noSeller}); err != nil {
		t.Fatalf("UpsertListings() error = %v", err)
	}
	if got := findListing(t, s, "a3"); got.SellerID != nil {
		t.Errorf("seller_id = %d, want seller ID 0 stored as no seller", *got.SellerID)
	}
	found, err := s.FindListings(t.Context(), []string{"m1", "m2", "a3", "m404"})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 3 || price(found["m1"]) != 100 || price(found["m2"]) != 200 {
		t.Fatalf("FindListings() = %v", found)
	}
	if _, ok := found["m404"]; ok {
		t.Error("FindListings() returned a listing that was never stored")
	}
}

func TestFindListingSummaries(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	t0 := time.Now().UTC().Truncate(time.Millisecond)
	raw, err := RawFromJSON([]byte(`{"itemId":"m1","title":"Fiets"}`))
	if err != nil {
		t.Fatal(err)
	}
	listing := testListing("m1", ptr(int64(100)))
	listing.Raw, listing.SellerID, listing.City = raw, ptr(int64(7)), "Utrecht"
	listing.Attributes = []Attribute{{Key: "condition", Value: "used"}}
	for i, at := range []time.Time{t0, t0.Add(time.Minute)} {
		listing.PriceCents = ptr(int64(100 - i))
		if err := s.UpsertListings(t.Context(), at, []SeenListing{listing}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetListingDetails(t.Context(), "m1", Details{Description: "Lange tekst", CheckedAt: t0}); err != nil {
		t.Fatal(err)
	}
	full := findListing(t, s, "m1")
	if full.Raw == nil || len(full.PriceHistory) != 2 || full.Details == nil {
		t.Fatalf("stored listing %+v lacks the raw response, history or details this test needs", full)
	}
	found, err := s.FindListingSummaries(t.Context(), []string{"m1", "m404"})
	if err != nil {
		t.Fatalf("FindListingSummaries() error = %v", err)
	}
	if _, ok := found["m404"]; ok || len(found) != 1 {
		t.Fatalf("FindListingSummaries() = %v, want only m1", found)
	}
	got := found["m1"]
	if got.Raw != nil {
		t.Errorf("summary raw = %v, want it left out", got.Raw)
	}
	// Everything else a search returned must still be there.
	want := ListingSummary{SeenListing: full.SeenListing, SchemaVersion: full.SchemaVersion, FirstSeenAt: full.FirstSeenAt, LastSeenAt: full.LastSeenAt}
	want.Raw = nil
	if !reflect.DeepEqual(got, want) || got.SchemaVersion == 0 {
		t.Errorf("summary = %+v, want %+v", got, want)
	}
	// ListingSummary has no field for the history and details, so decoding
	// it would drop them even if the server sent them. Ask the server
	// directly what the projection leaves.
	var sent bson.M
	if err := s.listings().FindOne(t.Context(), bson.D{{Key: "_id", Value: "m1"}}, options.FindOne().SetProjection(summaryProjection)).Decode(&sent); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"raw", "price_history", "details"} {
		if _, ok := sent[key]; ok {
			t.Errorf("summary projection still loads %s", key)
		}
	}
	if _, ok := sent["title"]; !ok {
		t.Errorf("summary projection returned %v, want the search fields", sent)
	}
}

func TestFindPriceHistories(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	t0 := time.Now().UTC().Truncate(time.Millisecond)
	for i, cents := range []int64{100, 90} {
		if err := s.UpsertListings(t.Context(), t0.Add(time.Duration(i)*time.Minute), []SeenListing{testListing("m1", ptr(cents))}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.UpsertListings(t.Context(), t0, []SeenListing{testListing("m2", nil)}); err != nil {
		t.Fatal(err)
	}
	found, err := s.FindPriceHistories(t.Context(), []string{"m1", "m2", "m404"})
	if err != nil {
		t.Fatalf("FindPriceHistories() error = %v", err)
	}
	if _, ok := found["m404"]; ok || len(found) != 2 {
		t.Fatalf("FindPriceHistories() = %v, want m1 and m2", found)
	}
	if want := []PricePoint{{PriceCents: 100, SeenAt: t0}, {PriceCents: 90, SeenAt: t0.Add(time.Minute)}}; !equalHistory(found["m1"], want) {
		t.Errorf("m1 history = %v, want %v", found["m1"], want)
	}
	if len(found["m2"]) != 0 {
		t.Errorf("m2 history = %v, want none: it never had a price", found["m2"])
	}
}

func TestPriceHistoryIsCapped(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	t0 := time.Now().UTC().Truncate(time.Millisecond)
	for i := range maxPriceHistory + 5 {
		if err := s.UpsertListings(t.Context(), t0.Add(time.Duration(i)*time.Second), []SeenListing{testListing("m1", ptr(int64(1000+i)))}); err != nil {
			t.Fatal(err)
		}
	}
	got := findListing(t, s, "m1")
	if len(got.PriceHistory) != maxPriceHistory {
		t.Fatalf("history length = %d, want %d", len(got.PriceHistory), maxPriceHistory)
	}
	if first, last := got.PriceHistory[0].PriceCents, got.PriceHistory[maxPriceHistory-1].PriceCents; first != 1005 || last != int64(1000+maxPriceHistory+4) {
		t.Errorf("history keeps %d..%d, want the most recent changes 1005..%d", first, last, 1000+maxPriceHistory+4)
	}
}

func TestSetListingDetails(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	t0 := time.Now().UTC().Truncate(time.Millisecond)
	if err := s.SetListingDetails(t.Context(), "m404", Details{CheckedAt: t0}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetListingDetails(unknown) error = %v, want ErrNotFound", err)
	}
	if err := s.UpsertListings(t.Context(), t0, []SeenListing{testListing("m1", nil)}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetListingDetails(t.Context(), "m1", Details{Description: "nieuw", CheckedAt: t0.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	// A scraper that fetched the page earlier but finished later is skipped.
	if err := s.SetListingDetails(t.Context(), "m1", Details{Description: "oud", CheckedAt: t0}); err != nil {
		t.Fatalf("stale SetListingDetails() error = %v, want it skipped without an error", err)
	}
	// The same check time again is a repeat: skipped too.
	if err := s.SetListingDetails(t.Context(), "m1", Details{Description: "herhaald", CheckedAt: t0.Add(time.Minute)}); err != nil {
		t.Fatalf("repeated SetListingDetails() error = %v", err)
	}
	if got := findListing(t, s, "m1"); got.Details == nil || got.Details.Description != "nieuw" {
		t.Errorf("details = %+v, want the newest check", got.Details)
	}
}

// TestSetListingDetailsOnOldDocument updates a listing stored before the
// current validator, without a title and with details lacking checked_at:
// moderate validation lets the update through, and the details without a
// check time count as the oldest check.
func TestSetListingDetailsOnOldDocument(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	t0 := time.Now().UTC().Truncate(time.Millisecond)
	old := bson.D{
		{Key: "_id", Value: "m1"}, {Key: "schema_version", Value: 1}, {Key: "url", Value: "u"}, {Key: "price_type", Value: "FIXED"},
		{Key: "details", Value: bson.D{{Key: "description", Value: "oud"}}},
		{Key: "first_seen_at", Value: t0}, {Key: "last_seen_at", Value: t0},
	}
	wrongType := slices.Clone(old)
	wrongType[0].Value = "m2"
	wrongType[4].Value = bson.D{{Key: "description", Value: "oud"}, {Key: "checked_at", Value: "gisteren"}}
	if _, err := s.listings().InsertMany(t.Context(), []any{old, wrongType}, options.InsertMany().SetBypassDocumentValidation(true)); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"m1", "m2"} {
		if err := s.SetListingDetails(t.Context(), id, Details{Description: "nieuw", CheckedAt: t0}); err != nil {
			t.Fatalf("SetListingDetails(%s) error = %v", id, err)
		}
		if got := findListing(t, s, id); got.Details == nil || got.Details.Description != "nieuw" {
			t.Errorf("%s: details = %+v, want the new check stored", id, got.Details)
		}
	}
}

// TestSetListingDetailsInsertedInBetween has a search store the listing just
// after SetListingDetails found none: the details must still be stored, not
// reported as not found or as already checked.
func TestSetListingDetailsInsertedInBetween(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	t0 := time.Now().UTC().Truncate(time.Millisecond)
	var once sync.Once
	s.hooks.afterMiss = func(ctx context.Context) {
		once.Do(func() {
			if err := s.UpsertListings(ctx, t0, []SeenListing{testListing("m1", nil)}); err != nil {
				t.Error(err)
			}
		})
	}
	if err := s.SetListingDetails(t.Context(), "m1", Details{Description: "nieuw", CheckedAt: t0}); err != nil {
		t.Fatalf("SetListingDetails() error = %v", err)
	}
	if got := findListing(t, s, "m1"); got.Details == nil || got.Details.Description != "nieuw" {
		t.Errorf("details = %+v, want them stored on the listing inserted in between", got.Details)
	}
}

func TestSellers(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	t0 := time.Now().UTC().Truncate(time.Millisecond)
	t1 := t0.Add(time.Minute)
	if err := s.UpsertSellers(t.Context(), t1, []SeenSeller{{ID: 7, Name: "Jan", Verified: true}}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertSellers(t.Context(), t0, []SeenSeller{{ID: 7, Name: "Jan B."}, {ID: 0, Name: "no seller"}}); err != nil {
		t.Fatal(err)
	}
	profile := Profile{BankVerified: true, Reviews: 12, Rating: 4.5, CheckedAt: t1}
	if err := s.SetSellerProfile(t.Context(), 7, profile); err != nil {
		t.Fatalf("SetSellerProfile() error = %v", err)
	}
	if err := s.SetSellerProfile(t.Context(), 7, Profile{Reviews: 1, CheckedAt: t0}); err != nil {
		t.Fatalf("stale SetSellerProfile() error = %v, want it skipped without an error", err)
	}
	found, err := s.FindSellers(t.Context(), []int64{7, 8, 0})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := found[7]
	if !ok || len(found) != 1 {
		t.Fatalf("FindSellers() = %v", found)
	}
	if got.Name != "Jan" || !got.Verified || !got.LastSeenAt.Equal(t1) || !got.FirstSeenAt.Equal(t0) {
		t.Errorf("seller = %+v first %v last %v, want the older search skipped except for first_seen_at (name Jan, verified, first %v, last %v)", got.SeenSeller, got.FirstSeenAt, got.LastSeenAt, t0, t1)
	}
	if got.Profile == nil || !got.Profile.BankVerified || got.Profile.Reviews != 12 || !got.Profile.CheckedAt.Equal(t1) {
		t.Errorf("profile = %+v, want the newest check", got.Profile)
	}
	if err := s.SetSellerProfile(t.Context(), 8, profile); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetSellerProfile(unknown) error = %v, want ErrNotFound", err)
	}
}

// TestUpsertSellersConcurrentInsert is TestUpsertListingsConcurrentInsert for
// sellers, whose upsert is a plain update instead of a pipeline.
func TestUpsertSellersConcurrentInsert(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	t0 := time.Now().UTC().Truncate(time.Millisecond)
	const writers = 8
	for round := range 25 {
		id := int64(1000 + round)
		var wg sync.WaitGroup
		errs := make(chan error, writers)
		for w := range writers {
			wg.Go(func() {
				errs <- s.UpsertSellers(t.Context(), t0.Add(time.Duration(w)*time.Second), []SeenSeller{{ID: id, Name: "writer " + strconv.Itoa(w)}})
			})
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("round %d: UpsertSellers() error = %v", round, err)
			}
		}
		found, err := s.FindSellers(t.Context(), []int64{id})
		if err != nil {
			t.Fatal(err)
		}
		got := found[id]
		if want := "writer " + strconv.Itoa(writers-1); got.Name != want || !got.LastSeenAt.Equal(t0.Add((writers-1)*time.Second)) || !got.FirstSeenAt.Equal(t0) {
			t.Fatalf("round %d: stored %q first %v last %v, want the newest name %q, first seen %v", round, got.Name, got.FirstSeenAt, got.LastSeenAt, want, t0)
		}
	}
}

func TestSearches(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	t0 := time.Now().UTC().Truncate(time.Millisecond)
	watch, other, job := testUUID(t), testUUID(t), testUUID(t)
	for i, at := range []time.Time{t0, t0.Add(time.Minute), t0.Add(2 * time.Minute)} {
		search := Search{WatchID: watch, ScraperID: "scraper-a", Params: map[string][]string{"query": {"fiets"}, "attributesByKey[]": {"a", "b"}},
			FetchedAt: at, Total: i, ItemIDs: []string{"m1", "a2"}}
		if _, err := s.InsertSearch(t.Context(), search); err != nil {
			t.Fatalf("InsertSearch() error = %v", err)
		}
	}
	if _, err := s.InsertSearch(t.Context(), Search{WatchID: other, FetchedAt: t0}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertSearch(t.Context(), Search{JobID: job, FetchedAt: t0.Add(time.Hour)}); err != nil {
		t.Fatalf("InsertSearch(price-check job) error = %v", err)
	}
	if n, err := s.searches().CountDocuments(t.Context(), bson.D{{Key: "job_id", Value: job}, {Key: "watch_id", Value: bson.D{{Key: "$exists", Value: false}}}}); err != nil || n != 1 {
		t.Errorf("stored %d job searches without a watch_id (err %v), want 1", n, err)
	}
	retryWatch, retryJob := testUUID(t), testUUID(t)
	for _, retry := range []Search{
		{ID: bson.NewObjectID(), WatchID: retryWatch, FetchedAt: t0},
		{ID: bson.NewObjectID(), JobID: retryJob, FetchedAt: t0},
	} {
		for range 2 { // a retry after an ambiguous error stores the same search again
			id, err := s.InsertSearch(t.Context(), retry)
			if err != nil || id != retry.ID {
				t.Fatalf("InsertSearch(fixed ID) = %v, %v; want %v, nil", id, err, retry.ID)
			}
		}
		if n, err := s.searches().CountDocuments(t.Context(), bson.D{{Key: "_id", Value: retry.ID}}); err != nil || n != 1 {
			t.Errorf("stored %d copies of a retried search (err %v), want 1", n, err)
		}
		for _, reused := range []Search{
			{ID: retry.ID, WatchID: testUUID(t), FetchedAt: t0},
			{ID: retry.ID, JobID: testUUID(t), FetchedAt: t0},
			{ID: retry.ID, WatchID: retry.WatchID, JobID: retry.JobID, FetchedAt: t0.Add(time.Minute)},
		} {
			if _, err := s.InsertSearch(t.Context(), reused); !errors.Is(err, ErrSearchIDInUse) {
				t.Errorf("InsertSearch(ID of another search: watch %q job %q at %v) error = %v, want ErrSearchIDInUse", reused.WatchID, reused.JobID, reused.FetchedAt, err)
			}
		}
	}
	got, err := s.FindSearches(t.Context(), watch, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Total != 2 || got[1].Total != 1 {
		t.Fatalf("FindSearches() = %+v, want the two newest", got)
	}
	if p := got[0].Params["attributesByKey[]"]; len(p) != 2 || !slices.Equal(got[0].ItemIDs, []string{"m1", "a2"}) || got[0].JobID != "" {
		t.Errorf("search %+v did not round-trip", got[0])
	}
}

// testUUID returns a random UUID in the form Postgres prints, which the
// searches validator requires for watch_id and job_id.
func testUUID(t *testing.T) string {
	t.Helper()
	h := bson.NewObjectID().Hex() + bson.NewObjectID().Hex()[:8]
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func listIndexes(t *testing.T, collection *mongo.Collection) map[string]bson.M {
	t.Helper()
	cursor, err := collection.Indexes().List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var indexes []bson.M
	if err := cursor.All(t.Context(), &indexes); err != nil {
		t.Fatal(err)
	}
	out := map[string]bson.M{}
	for _, index := range indexes {
		if name, ok := index["name"].(string); ok {
			out[name] = index
		}
	}
	return out
}

func collectionOption(t *testing.T, s *Store, collection, key string) string {
	t.Helper()
	specs, err := s.db.ListCollectionSpecifications(t.Context(), bson.D{{Key: "name", Value: collection}})
	if err != nil || len(specs) != 1 {
		t.Fatalf("list collection %s: %v, %v", collection, specs, err)
	}
	value, _ := specs[0].Options.Lookup(key).StringValueOK()
	return value
}

func ttlSeconds(t *testing.T, s *Store) int64 {
	t.Helper()
	index, ok := listIndexes(t, s.searches())[searchTTLIndex]
	if !ok {
		t.Fatal("TTL index missing")
	}
	switch v := index["expireAfterSeconds"].(type) {
	case int32:
		return int64(v)
	case int64:
		return v
	case float64:
		return int64(v)
	}
	t.Fatalf("expireAfterSeconds has type %T", index["expireAfterSeconds"])
	return 0
}

func equalHistory(got, want []PricePoint) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i].PriceCents != want[i].PriceCents || !got[i].SeenAt.Equal(want[i].SeenAt) {
			return false
		}
	}
	return true
}

// skipWithoutDatabase skips a test whose database URL is not set, unless
// REQUIRE_DATABASE_TESTS is set (as in CI), where a missing URL must fail
// instead of passing silently.
func skipWithoutDatabase(t *testing.T, message string) {
	t.Helper()
	if os.Getenv("REQUIRE_DATABASE_TESTS") != "" {
		t.Fatal(message + "; REQUIRE_DATABASE_TESTS is set")
	}
	t.Skip(message)
}

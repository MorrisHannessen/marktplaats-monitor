// Package products stores what Marktplaats tells us in MongoDB: every listing
// and seller profile it returns, and every search we run against it. What the
// app decides about that data (watches, alerts, scam verdicts) lives in
// Postgres and points here by item ID.
package products

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/readpref"
)

const (
	listingsCollection = "listings"
	sellersCollection  = "sellers"
	searchesCollection = "searches"
	schemaCollection   = "schema_info"

	// collectionsVersion identifies the validators and indexes that
	// EnsureSchema sets up. Bump it whenever any of them changes: an older
	// build's migrate run then leaves the newer setup alone, and CheckSchema
	// makes the app wait for migrate. Like a Postgres migration, a change must
	// keep working for the previous build (internal/db/migrations/README.md):
	// loosen a validator in one release and tighten it in a later one.
	collectionsVersion = 4

	// schemaVersion is written to every document so a later change to the
	// document shape can tell old documents from new ones.
	schemaVersion = 1

	// DefaultSearchRetention is how long searches are kept before the TTL
	// index removes them. Listings and sellers are deleted by the
	// prune-listings command (retention.go).
	DefaultSearchRetention = 30 * 24 * time.Hour

	// maxPriceHistory bounds the price_history array of a listing.
	maxPriceHistory = 100

	searchTTLIndex  = "fetched_at_ttl"
	validationLevel = "moderate"
)

// MongoDB server error codes handled by this package.
const (
	codeUnauthorized         = 13
	codeNamespaceExists      = 48
	codeIndexOptionsConflict = 85
	codeDuplicateKey         = 11000
)

var (
	// ErrNotFound means the listing or seller to update has not been stored yet.
	ErrNotFound = errors.New("not found")
	// ErrNotAuthorized means the MongoDB user lacks a privilege EnsureSchema
	// needs: it is meant for the migrate user, not the app user.
	ErrNotAuthorized = errors.New("not authorized")
	// ErrSchemaOutdated means the collections were set up for an older build,
	// or not at all: run the migrate command first.
	ErrSchemaOutdated = errors.New("collections outdated, run the migrate command")
)

// BatchError reports the items of a batch that could not be stored, keyed by
// item or seller ID. The batch's other items were stored, or skipped as stale,
// as usual, so a caller can carry on with them.
type BatchError[K comparable] struct {
	Failed []ItemError[K]
}

// ItemError is why one item of a batch was not stored.
type ItemError[K comparable] struct {
	ID  K
	Err error
}

func (e *BatchError[K]) Error() string {
	if len(e.Failed) == 0 {
		return "no items failed"
	}
	first := e.Failed[0]
	if len(e.Failed) == 1 {
		return fmt.Sprintf("item %v not stored: %v", first.ID, first.Err)
	}
	return fmt.Sprintf("%d items not stored, first %v: %v", len(e.Failed), first.ID, first.Err)
}

// Unwrap lets errors.Is and errors.As look at every item's error.
func (e *BatchError[K]) Unwrap() []error {
	errs := make([]error, len(e.Failed))
	for i, item := range e.Failed {
		errs[i] = item.Err
	}
	return errs
}

// IDs returns the IDs of the items that were not stored.
func (e *BatchError[K]) IDs() []K {
	ids := make([]K, len(e.Failed))
	for i, item := range e.Failed {
		ids[i] = item.ID
	}
	return ids
}

// Store reads and writes the listings, sellers and searches collections. It is
// safe for concurrent use.
type Store struct {
	db              *mongo.Database
	searchRetention time.Duration
	hooks           hooks
}

// hooks let tests act between the steps of a write, to reproduce what a
// concurrent writer or a failing network would do there. They are nil outside
// tests.
type hooks struct {
	// beforeRetry runs before upsertSkippingStale retries duplicate writes.
	beforeRetry func(ctx context.Context)
	// afterMiss runs after an update in updateUnlessStale matched nothing.
	afterMiss func(ctx context.Context)
}

func callHook(ctx context.Context, hook func(context.Context)) {
	if hook != nil {
		hook(ctx)
	}
}

// Option configures a Store.
type Option func(*Store)

// WithSearchRetention sets how long the TTL index set up by EnsureSchema keeps
// searches. It has no effect on other methods.
func WithSearchRetention(d time.Duration) Option {
	return func(s *Store) { s.searchRetention = d }
}

// New returns a Store for db. The migrate command sets up the collections with
// EnsureSchema; the app checks with CheckSchema at startup that it has.
func New(db *mongo.Database, opts ...Option) *Store {
	s := &Store{db: db, searchRetention: DefaultSearchRetention}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Ping reports whether MongoDB answers.
func (s *Store) Ping(ctx context.Context) error {
	return s.db.Client().Ping(ctx, readpref.Primary())
}

func (s *Store) listings() *mongo.Collection { return s.db.Collection(listingsCollection) }
func (s *Store) sellers() *mongo.Collection  { return s.db.Collection(sellersCollection) }
func (s *Store) searches() *mongo.Collection { return s.db.Collection(searchesCollection) }

// EnsureSchema creates the collections with their validators and indexes, and
// sets the search TTL to the store's retention. Only the migrate command runs
// it, signed in as the migrate user (readWrite and dbAdmin, see
// config/mongo-init); the app user gets ErrNotAuthorized. It is safe to repeat
// and to run from several processes at once. When a newer build has already
// set up the collections, it leaves them alone instead of reverting them.
//
// It has no deadline of its own: building an index on a large collection can
// take minutes, so the caller decides how long to wait.
func (s *Store) EnsureSchema(ctx context.Context) error {
	stored, err := s.storedCollectionsVersion(ctx)
	if err != nil {
		return err
	}
	if stored > collectionsVersion {
		return nil
	}
	for _, c := range []struct {
		name      string
		validator bson.D
	}{
		{listingsCollection, listingValidator},
		{sellersCollection, sellerValidator},
		{searchesCollection, searchValidator},
	} {
		if err := s.ensureCollection(ctx, c.name, c.validator); err != nil {
			return err
		}
	}
	// Listings and sellers are read by _id; the other indexes serve the
	// deletes in retention.go. Add an index together with the query that
	// needs it.
	for _, index := range retentionIndexes {
		if _, err := s.db.Collection(index.collection).Indexes().CreateOne(ctx, index.model); err != nil {
			return s.schemaError("create "+index.collection+" index", err)
		}
	}
	if _, err := s.searches().Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "watch_id", Value: 1}, {Key: "fetched_at", Value: -1}},
	}); err != nil {
		return s.schemaError("create searches index", err)
	}
	if err := s.ensureSearchTTL(ctx); err != nil {
		return err
	}
	// $max: a newer version recorded concurrently is never lowered.
	_, err = s.db.Collection(schemaCollection).UpdateOne(ctx,
		bson.D{{Key: "_id", Value: "collections"}},
		bson.D{{Key: "$max", Value: bson.D{{Key: "version", Value: collectionsVersion}}}},
		options.UpdateOne().SetUpsert(true))
	if err != nil {
		return s.schemaError("record schema version", err)
	}
	return nil
}

// SchemaVersions compares the collections of a database with the ones this
// build expects.
type SchemaVersions struct {
	// Database is the collectionsVersion recorded by the newest migrate run,
	// 0 when none has run.
	Database int
	// Code is the collectionsVersion of this build.
	Code int
}

// CheckSchema reports whether migrate has set up the collections for this
// build. It returns an error wrapping ErrSchemaOutdated when they are older. A
// newer setup is accepted, because each change keeps working for the previous
// build, so an older image can still run after a rollback. It needs only find
// on schema_info.
func (s *Store) CheckSchema(ctx context.Context) (SchemaVersions, error) {
	stored, err := s.storedCollectionsVersion(ctx)
	versions := SchemaVersions{Database: stored, Code: collectionsVersion}
	if err != nil {
		return versions, err
	}
	if stored < collectionsVersion {
		return versions, fmt.Errorf("mongodb collections are at version %d, this build needs %d: %w", stored, collectionsVersion, ErrSchemaOutdated)
	}
	return versions, nil
}

// storedCollectionsVersion returns the collectionsVersion of the newest
// build that set up this database, or 0 when none has yet.
func (s *Store) storedCollectionsVersion(ctx context.Context) (int, error) {
	var info struct {
		Version int `bson:"version"`
	}
	err := s.db.Collection(schemaCollection).FindOne(ctx, bson.D{{Key: "_id", Value: "collections"}}).Decode(&info)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}
	return info.Version, nil
}

// ensureCollection creates a collection, or updates its validator when it
// exists with different options. The server accepts a create with exactly the
// options a collection already has, which is why validators are ordered bson.D.
//
// Validation is moderate: inserts and updates of valid documents are checked,
// but a document stored before a validator change can still be updated, so a
// stricter validator never makes older listings impossible to update.
func (s *Store) ensureCollection(ctx context.Context, name string, validator bson.D) error {
	err := s.db.CreateCollection(ctx, name, options.CreateCollection().
		SetValidator(validator).
		SetValidationLevel(validationLevel).
		SetValidationAction("error"))
	if err == nil {
		return nil
	}
	if !hasErrorCode(err, codeNamespaceExists) {
		return s.schemaError("create "+name+" collection", err)
	}
	err = s.db.RunCommand(ctx, bson.D{
		{Key: "collMod", Value: name},
		{Key: "validator", Value: validator},
		{Key: "validationLevel", Value: validationLevel},
		{Key: "validationAction", Value: "error"},
	}).Err()
	if err != nil {
		return s.schemaError("update "+name+" validator", err)
	}
	return nil
}

// ensureSearchTTL creates the TTL index on searches.fetched_at, or changes its
// expiry when searchRetention differs from the existing index.
func (s *Store) ensureSearchTTL(ctx context.Context) error {
	if s.searchRetention < time.Second || s.searchRetention/time.Second > math.MaxInt32 {
		return fmt.Errorf("search retention %v is out of range", s.searchRetention)
	}
	seconds := int32(s.searchRetention / time.Second)
	_, err := s.searches().Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "fetched_at", Value: 1}},
		Options: options.Index().SetName(searchTTLIndex).SetExpireAfterSeconds(seconds),
	})
	if err == nil {
		return nil
	}
	if !hasErrorCode(err, codeIndexOptionsConflict) {
		return s.schemaError("create searches TTL index", err)
	}
	err = s.db.RunCommand(ctx, bson.D{
		{Key: "collMod", Value: searchesCollection},
		{Key: "index", Value: bson.D{{Key: "name", Value: searchTTLIndex}, {Key: "expireAfterSeconds", Value: seconds}}},
	}).Err()
	if err != nil {
		return s.schemaError("update searches TTL index", err)
	}
	return nil
}

// schemaError wraps an error from setting up the collections. A missing
// privilege becomes ErrNotAuthorized without the server's message, which for
// collMod repeats the whole validator.
func (s *Store) schemaError(action string, err error) error {
	if hasErrorCode(err, codeUnauthorized) {
		return fmt.Errorf("%s: %w: only the migrate command sets up the collections, signed in as a user with readWrite and dbAdmin on database %s (see config/mongo-init)", action, ErrNotAuthorized, s.db.Name())
	}
	return fmt.Errorf("%s: %w", action, err)
}

func hasErrorCode(err error, code int) bool {
	var serverErr mongo.ServerError
	return errors.As(err, &serverErr) && serverErr.HasErrorCode(code)
}

// staleGuard is the upsert filter for a write seen at seenAt: it matches the
// stored document only when that is older, or has no last_seen_at date. A
// write with the same time as the stored one is a repeat (a retry, or another
// scraper's response from the same millisecond) and is skipped, so the price
// history never gains an entry from it.
func staleGuard(id any, seenAt time.Time) bson.D {
	return bson.D{
		{Key: "_id", Value: id},
		{Key: "$or", Value: bson.A{
			bson.D{{Key: "last_seen_at", Value: bson.D{{Key: "$lt", Value: seenAt}}}},
			bson.D{{Key: "last_seen_at", Value: notADate}},
		}},
	}
}

// notADate matches a field that is missing, null or of another type. Those
// count as the oldest time: $lt and $gte compare only dates with a date, so
// without this a field of the wrong type would block every later write.
var notADate = bson.D{{Key: "$not", Value: bson.D{{Key: "$type", Value: "date"}}}}

// upsertSkippingStale runs upserts filtered by staleGuard; ids[i] is the _id
// that models[i] writes. For a stale write the upsert tries to insert a second
// document with the same _id and fails with a duplicate key error: that write
// is skipped, and only moves first_seen_at back when it saw the item earlier.
// Two writers inserting the same new document collide the same way, so every
// duplicate is retried once; by then the document exists and the filter
// decides. Items that fail otherwise are returned as a *BatchError after the
// retry, so they never cost another item of the batch its write. Once the
// first write is done, the BatchError names every item not known to be stored
// or stale, including those of a retry that failed as a whole.
func upsertSkippingStale[K comparable](ctx context.Context, collection *mongo.Collection, h hooks, seenAt time.Time, ids []K, models []mongo.WriteModel) error {
	write := func(models []mongo.WriteModel) error {
		_, err := collection.BulkWrite(ctx, models, options.BulkWrite().SetOrdered(false))
		return err
	}
	err := write(models)
	if err == nil {
		return nil
	}
	duplicates, failed, ok := splitWriteErrors(err)
	if !ok {
		return err
	}
	batchErr := &BatchError[K]{}
	fail := func(id K, err error) { batchErr.Failed = append(batchErr.Failed, ItemError[K]{ID: id, Err: err}) }
	for _, f := range failed {
		fail(ids[f.Index], f.WriteError)
	}
	var stale []K
	if len(duplicates) > 0 {
		retry := make([]mongo.WriteModel, len(duplicates))
		retryIDs := make([]K, len(duplicates))
		for i, index := range duplicates {
			retry[i], retryIDs[i] = models[index], ids[index]
		}
		callHook(ctx, h.beforeRetry)
		if err := write(retry); err != nil {
			retryDuplicates, retryFailed, ok := splitWriteErrors(err)
			if !ok {
				// Nothing is known about any retried item.
				for _, id := range retryIDs {
					fail(id, err)
				}
			}
			// Duplicates now mean the stored document is not older: stale.
			for _, index := range retryDuplicates {
				stale = append(stale, retryIDs[index])
			}
			for _, f := range retryFailed {
				fail(retryIDs[f.Index], f.WriteError)
			}
		}
	}
	if err := lowerFirstSeen(ctx, collection, seenAt, stale); err != nil {
		for _, id := range stale {
			fail(id, err)
		}
	}
	if len(batchErr.Failed) > 0 {
		return batchErr
	}
	return nil
}

// lowerFirstSeen sets first_seen_at to seenAt on the documents with ids whose
// first_seen_at is later. A stale write still shows the item existed at
// seenAt: when a newer search inserted the listing first, the older one that
// arrives afterwards moves first_seen_at back to when it was really first seen.
func lowerFirstSeen[K comparable](ctx context.Context, collection *mongo.Collection, seenAt time.Time, ids []K) error {
	if len(ids) == 0 {
		return nil
	}
	models := make([]mongo.WriteModel, len(ids))
	for i, id := range ids {
		models[i] = mongo.NewUpdateOneModel().
			SetFilter(bson.D{{Key: "_id", Value: id}, {Key: "first_seen_at", Value: bson.D{{Key: "$gt", Value: seenAt}}}}).
			SetUpdate(bson.D{{Key: "$set", Value: bson.D{{Key: "first_seen_at", Value: seenAt}}}})
	}
	if _, err := collection.BulkWrite(ctx, models, options.BulkWrite().SetOrdered(false)); err != nil {
		return fmt.Errorf("lower first_seen_at: %w", err)
	}
	return nil
}

// splitWriteErrors sorts the write errors of a bulk write into the positions
// of writes that failed with a duplicate _id and all other failures. It
// returns false when err is not a bulk write error or includes a write
// concern error.
func splitWriteErrors(err error) (duplicates []int, failed []mongo.BulkWriteError, ok bool) {
	var bulkErr mongo.BulkWriteException
	if !errors.As(err, &bulkErr) || bulkErr.WriteConcernError != nil || len(bulkErr.WriteErrors) == 0 {
		return nil, nil, false
	}
	for _, writeErr := range bulkErr.WriteErrors {
		if isDuplicateID(writeErr.WriteError) {
			duplicates = append(duplicates, writeErr.Index)
		} else {
			failed = append(failed, writeErr)
		}
	}
	return duplicates, failed, true
}

// lastByKey drops all but the last item for each key, keeping the order of
// those last items. One search can list the same item or seller twice; writing
// both with the same time would add a duplicate price_history entry.
func lastByKey[T any, K comparable](items []T, key func(T) K) []T {
	last := make(map[K]int, len(items))
	for i, item := range items {
		last[key(item)] = i
	}
	out := make([]T, 0, len(last))
	for i, item := range items {
		if last[key(item)] == i {
			out = append(out, item)
		}
	}
	return out
}

func isDuplicateID(writeErr mongo.WriteError) bool {
	if writeErr.Code != codeDuplicateKey {
		return false
	}
	if pattern, err := writeErr.Raw.LookupErr("keyPattern"); err == nil {
		if doc, ok := pattern.DocumentOK(); ok {
			keys, err := doc.Elements()
			return err == nil && len(keys) == 1 && keys[0].Key() == "_id"
		}
	}
	return strings.Contains(writeErr.Message, " index: _id_ ")
}

// updateUnlessStale sets field on the document with id unless the stored
// field.checked_at is the same as checkedAt or later. A stored field without
// a checked_at date counts as the oldest check. It returns ErrNotFound when
// there is no such document.
func updateUnlessStale(ctx context.Context, collection *mongo.Collection, h hooks, id any, field string, value any, checkedAt time.Time) error {
	checked := field + ".checked_at"
	filter := bson.D{
		{Key: "_id", Value: id},
		{Key: "$or", Value: bson.A{
			bson.D{{Key: checked, Value: bson.D{{Key: "$lt", Value: checkedAt}}}},
			bson.D{{Key: checked, Value: notADate}}, // also when the field itself is missing
		}},
	}
	newer := bson.D{{Key: "_id", Value: id}, {Key: checked, Value: bson.D{{Key: "$gte", Value: checkedAt}}}}
	// A miss means the document is missing or already has a check that is not
	// older. Asking for that check, not just for the document, keeps a
	// document inserted in between from passing as already checked: the second
	// attempt updates it.
	for range 2 {
		result, err := collection.UpdateOne(ctx, filter, bson.D{{Key: "$set", Value: bson.D{{Key: field, Value: value}}}})
		if err != nil {
			return err
		}
		if result.MatchedCount > 0 {
			return nil
		}
		callHook(ctx, h.afterMiss)
		n, err := collection.CountDocuments(ctx, newer, options.Count().SetLimit(1))
		if err != nil {
			return err
		}
		if n > 0 {
			return nil // the same or a newer check is already stored
		}
	}
	return ErrNotFound
}

func doc(fields ...bson.E) bson.D { return bson.D(fields) }

func field(key string, value any) bson.E { return bson.E{Key: key, Value: value} }

var (
	date      = doc(field("bsonType", "date"))
	str       = doc(field("bsonType", "string"))
	integer   = doc(field("bsonType", bson.A{"int", "long"}))
	optionalN = doc(field("bsonType", bson.A{"int", "long", "null"}))
	// checked is a subdocument written by updateUnlessStale.
	checked = doc(
		field("bsonType", bson.A{"object", "null"}),
		field("required", bson.A{"checked_at"}),
		field("properties", doc(field("checked_at", date))),
	)
)

var listingValidator = doc(field("$jsonSchema", doc(
	field("bsonType", "object"),
	field("required", bson.A{"_id", "schema_version", "title", "url", "price_type", "first_seen_at", "last_seen_at"}),
	field("properties", doc(
		field("_id", doc(field("bsonType", "string"), field("pattern", `^[ma][0-9]+$`))),
		field("schema_version", integer),
		field("title", str),
		field("url", str),
		field("price_cents", optionalN),
		field("price_type", str),
		field("seller_id", doc(field("bsonType", bson.A{"int", "long", "null"}), field("minimum", 1))),
		field("price_history", doc(
			field("bsonType", "array"),
			field("maxItems", maxPriceHistory),
			field("items", doc(
				field("bsonType", "object"),
				field("required", bson.A{"price_cents", "seen_at"}),
				field("properties", doc(field("price_cents", integer), field("seen_at", date))),
			)),
		)),
		field("details", checked),
		field("first_seen_at", date),
		field("last_seen_at", date),
	)),
)))

var sellerValidator = doc(field("$jsonSchema", doc(
	field("bsonType", "object"),
	field("required", bson.A{"_id", "schema_version", "name", "first_seen_at", "last_seen_at"}),
	field("properties", doc(
		field("_id", doc(field("bsonType", bson.A{"int", "long"}), field("minimum", 1))),
		field("schema_version", integer),
		field("name", str),
		field("profile", checked),
		field("first_seen_at", date),
		field("last_seen_at", date),
	)),
)))

// postgresUUID matches a UUID as Postgres prints it.
var postgresUUID = doc(field("bsonType", "string"), field("pattern", `^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`))

// Version 3 made watch_id a UUID and added job_id. That is stricter than
// version 2, but no release stored searches before it.
var searchValidator = doc(field("$jsonSchema", doc(
	field("bsonType", "object"),
	field("required", bson.A{"schema_version", "fetched_at", "total", "item_ids"}),
	// A search belongs to a watch or to a price-check job, never to both.
	field("oneOf", bson.A{
		doc(field("required", bson.A{"watch_id"})),
		doc(field("required", bson.A{"job_id"})),
	}),
	field("properties", doc(
		field("schema_version", integer),
		field("watch_id", postgresUUID),
		field("job_id", postgresUUID),
		field("scraper_id", str),
		// The TTL index only expires documents whose fetched_at is a date.
		field("fetched_at", date),
		field("total", integer),
		field("item_ids", doc(field("bsonType", "array"), field("items", str))),
	)),
)))

package products

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Search is one call to the Marktplaats search API: what was asked and which
// listings came back, in order. The listings themselves, raw response
// included, are on their listing documents. Searches expire after the store's
// search retention through the TTL index on fetched_at.
type Search struct {
	ID            bson.ObjectID `bson:"_id,omitempty"`
	SchemaVersion int           `bson:"schema_version"`
	// Exactly one of WatchID and JobID is set: the Postgres ID of the watch
	// that ran the search, or of the price-check job (search_jobs) it was for.
	// Both are UUIDs in their lowercase text form, as Postgres prints them.
	WatchID   string `bson:"watch_id,omitempty"`
	JobID     string `bson:"job_id,omitempty"`
	ScraperID string `bson:"scraper_id"`
	// Params are the query parameters sent to the search endpoint.
	Params    map[string][]string `bson:"params"`
	FetchedAt time.Time           `bson:"fetched_at"`
	// Total is the result count Marktplaats reported, not len(ItemIDs).
	Total   int      `bson:"total"`
	ItemIDs []string `bson:"item_ids"`
}

// InsertSearch stores a search and returns its ID. Give the search an ID
// (bson.NewObjectID) before the first attempt to make retries safe: storing
// the same search again is a no-op, not a second copy, and an ID that belongs
// to a different search gives ErrSearchIDInUse. Without an ID, a new one is
// generated.
func (s *Store) InsertSearch(ctx context.Context, search Search) (bson.ObjectID, error) {
	if search.FetchedAt.IsZero() {
		return bson.ObjectID{}, errors.New("insert search: FetchedAt is required")
	}
	if (search.WatchID == "") == (search.JobID == "") {
		return bson.ObjectID{}, errors.New("insert search: set exactly one of WatchID and JobID")
	}
	if search.ID.IsZero() {
		search.ID = bson.NewObjectID()
	}
	search.SchemaVersion = schemaVersion
	search.FetchedAt = search.FetchedAt.UTC().Truncate(time.Millisecond)
	if search.ItemIDs == nil {
		search.ItemIDs = []string{}
	}
	_, err := s.searches().InsertOne(ctx, search)
	if err == nil {
		return search.ID, nil
	}
	if !mongo.IsDuplicateKeyError(err) {
		return bson.ObjectID{}, fmt.Errorf("insert search: %w", err)
	}
	// _id is the only unique index on searches. The stored search is this one
	// only when it is for the same watch or job and time; anything else is an
	// ID reused by mistake, and silently keeping the other search would lose
	// this one.
	var stored struct {
		WatchID   string    `bson:"watch_id"`
		JobID     string    `bson:"job_id"`
		FetchedAt time.Time `bson:"fetched_at"`
	}
	if err := s.searches().FindOne(ctx, bson.D{{Key: "_id", Value: search.ID}}).Decode(&stored); err != nil {
		return bson.ObjectID{}, fmt.Errorf("insert search: read the search stored under ID %s: %w", search.ID.Hex(), err)
	}
	if stored.WatchID != search.WatchID || stored.JobID != search.JobID || !stored.FetchedAt.Equal(search.FetchedAt) {
		return bson.ObjectID{}, fmt.Errorf("insert search %s: %w", search.ID.Hex(), ErrSearchIDInUse)
	}
	return search.ID, nil
}

// ErrSearchIDInUse means InsertSearch was given the ID of a different search.
var ErrSearchIDInUse = errors.New("ID already used by another search")

// SearchesSince returns how many searches were made since then, by every
// scraper, for watches and price checks.
func (s *Store) SearchesSince(ctx context.Context, since time.Time) (int64, error) {
	n, err := s.searches().CountDocuments(ctx, bson.D{{Key: "fetched_at", Value: bson.D{{Key: "$gte", Value: since}}}})
	if err != nil {
		return 0, fmt.Errorf("count searches: %w", err)
	}
	return n, nil
}

// FindSearches returns the most recent searches for a watch, newest first.
func (s *Store) FindSearches(ctx context.Context, watchID string, limit int64) ([]Search, error) {
	if watchID == "" {
		return nil, errors.New("find searches: watchID is required")
	}
	if limit <= 0 {
		return nil, errors.New("find searches: limit must be positive")
	}
	cursor, err := s.searches().Find(ctx, bson.D{{Key: "watch_id", Value: watchID}},
		options.Find().SetSort(bson.D{{Key: "fetched_at", Value: -1}}).SetLimit(limit))
	if err != nil {
		return nil, fmt.Errorf("find searches: %w", err)
	}
	var out []Search
	if err = cursor.All(ctx, &out); err != nil {
		return nil, fmt.Errorf("read searches: %w", err)
	}
	return out, nil
}

// RawFromJSON converts a JSON object from a Marktplaats response into a BSON
// document for the Raw fields of listings and sellers, keeping key order. Nothing is read as Extended
// JSON: an object such as {"$date": 1} stays a plain object. Numbers keep
// their exact value: whole numbers become int32 or int64, others float64 when
// it holds the number exactly, then Decimal128, and otherwise the number's
// original text.
//
// "Exactly" means the float64's shortest decimal form is the same number, so
// 52.37 stays a double although no double equals 52.37 to the last binary
// digit. Marktplaats produces these responses from doubles, so that double is
// the number it meant; demanding binary equality would store almost every
// coordinate and price as Decimal128.
func RawFromJSON(data []byte) (bson.Raw, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return nil, errors.New("raw response is not a JSON object")
	}
	object, err := decodeObject(dec)
	if err != nil {
		return nil, fmt.Errorf("convert raw response: %w", err)
	}
	if _, err = dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("convert raw response: data after the JSON object")
	}
	raw, err := bson.Marshal(object)
	if err != nil {
		return nil, fmt.Errorf("convert raw response: %w", err)
	}
	return raw, nil
}

// decodeObject reads the members of an object whose "{" was already read.
func decodeObject(dec *json.Decoder) (bson.D, error) {
	object := bson.D{}
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := token.(string)
		if !ok {
			return nil, errors.New("object key is not a string")
		}
		value, err := decodeValue(dec)
		if err != nil {
			return nil, err
		}
		object = append(object, bson.E{Key: key, Value: value})
	}
	_, err := dec.Token() // "}"
	return object, err
}

func decodeValue(dec *json.Decoder) (any, error) {
	token, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch v := token.(type) {
	case json.Delim:
		if v == '{' {
			return decodeObject(dec)
		}
		array := bson.A{}
		for dec.More() {
			value, err := decodeValue(dec)
			if err != nil {
				return nil, err
			}
			array = append(array, value)
		}
		_, err = dec.Token() // "]"
		return array, err
	case json.Number:
		return decodeNumber(v), nil
	default: // string, bool or nil
		return v, nil
	}
}

func decodeNumber(n json.Number) any {
	text := n.String()
	if !strings.ContainsAny(text, ".eE") {
		if i, err := n.Int64(); err == nil {
			switch {
			case i == 0 && strings.HasPrefix(text, "-"):
				return math.Copysign(0, -1)
			case i >= math.MinInt32 && i <= math.MaxInt32:
				return int32(i)
			default:
				return i
			}
		}
	} else if f, err := strconv.ParseFloat(text, 64); err == nil && sameDecimal(text, strconv.FormatFloat(f, 'g', -1, 64)) {
		return f
	}
	if d, err := bson.ParseDecimal128(text); err == nil && sameDecimal(text, d.String()) {
		return d
	}
	return text
}

// sameDecimal reports whether two decimal number literals have the same
// value, so 1.50, 1.5 and 15E-1 match.
func sameDecimal(a, b string) bool {
	x, okA := normalizeDecimal(a)
	y, okB := normalizeDecimal(b)
	return okA && okB && x == y
}

type decimalParts struct {
	negative bool
	digits   string // significant digits without leading or trailing zeros
	exponent int
}

func normalizeDecimal(text string) (decimalParts, bool) {
	var p decimalParts
	if rest, ok := strings.CutPrefix(text, "-"); ok {
		p.negative, text = true, rest
	} else {
		text = strings.TrimPrefix(text, "+")
	}
	mantissa := text
	if i := strings.IndexAny(text, "eE"); i >= 0 {
		exponent, err := strconv.Atoi(text[i+1:])
		if err != nil {
			return p, false
		}
		mantissa, p.exponent = text[:i], exponent
	}
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := whole + fraction
	if digits == "" {
		return p, false
	}
	for _, c := range digits {
		if c < '0' || c > '9' {
			return p, false
		}
	}
	p.exponent -= len(fraction)
	digits = strings.TrimLeft(digits, "0")
	if digits == "" {
		return decimalParts{negative: p.negative}, true
	}
	significant := strings.TrimRight(digits, "0")
	p.digits, p.exponent = significant, p.exponent+len(digits)-len(significant)
	return p, true
}

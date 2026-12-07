package products

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// SeenListing is a listing as a search result returned it. Every search
// overwrites these fields, so none of them is omitted when empty.
type SeenListing struct {
	ID string `bson:"_id"`
	// Title and Summary as shown in search results; Summary is the first
	// ~200 characters of the description. The full text is in Details.
	Title        string      `bson:"title"`
	Summary      string      `bson:"summary"`
	URL          string      `bson:"url"`
	PriceCents   *int64      `bson:"price_cents"`
	PriceType    string      `bson:"price_type"`
	CategoryID   int         `bson:"category_id"`
	City         string      `bson:"city"`
	Latitude     *float64    `bson:"lat"`
	Longitude    *float64    `bson:"lng"`
	CountryLevel bool        `bson:"country_level"`
	Abroad       bool        `bson:"abroad"`
	Reserved     bool        `bson:"reserved"`
	Promoted     bool        `bson:"promoted"`
	Delivery     string      `bson:"delivery"`
	Attributes   []Attribute `bson:"attributes"`
	// SellerID is nil for a listing that shows no seller; UpsertListings
	// stores an ID of 0 or less as nil too.
	SellerID  *int64   `bson:"seller_id"`
	ImageURLs []string `bson:"image_urls"`
	// Raw is the listing exactly as the search response contained it. The
	// encoder cannot write an empty bson.Raw, so it is omitted here and stored
	// as null by UpsertListings.
	Raw bson.Raw `bson:"raw,omitempty"`
}

// Attribute is one key/value pair of a search result's attributes. They are a
// list, not a map, because Marktplaats returns a list that can repeat a key.
type Attribute struct {
	Key   string `bson:"key"`
	Value string `bson:"value"`
}

// Details come from the listing page, which is fetched far less often than
// searches run. They live in their own subdocument so a search never
// overwrites them.
type Details struct {
	Description string   `bson:"description"`
	ImageURLs   []string `bson:"image_urls"`
	// ImageCount is the number of photos in the gallery; ImageURLs keeps only
	// some of them.
	ImageCount int        `bson:"image_count"`
	PostedAt   *time.Time `bson:"posted_at"`
	// CountryLevel means the listing page shows only "Nederland" as the
	// seller's location.
	CountryLevel      bool      `bson:"country_level"`
	Views             int       `bson:"views"`
	Favorites         int       `bson:"favorites"`
	BuyerProtection   *bool     `bson:"buyer_protection"`
	BuyItNow          bool      `bson:"buy_it_now"`
	SellerActiveYears *int      `bson:"seller_active_years"`
	SellerBusiness    bool      `bson:"seller_business"`
	CheckedAt         time.Time `bson:"checked_at"`
}

// ListingBids are the bids the listing page showed, read for a price check
// and reused by the next ones for a while. Who bid is not stored.
type ListingBids struct {
	Bids      []BidPoint `bson:"bids"`
	CheckedAt time.Time  `bson:"checked_at"`
}

// BidPoint is one bid: the amount and when it was made.
type BidPoint struct {
	Cents int64     `bson:"cents"`
	At    time.Time `bson:"at"`
}

// PricePoint records a price the first time it was seen.
type PricePoint struct {
	PriceCents int64     `bson:"price_cents"`
	SeenAt     time.Time `bson:"seen_at"`
}

// Listing is a stored listing: the latest search data plus what the store
// keeps across searches.
type Listing struct {
	SeenListing   `bson:",inline"`
	SchemaVersion int `bson:"schema_version"`
	// PriceHistory has an entry each time the price changed, oldest first,
	// capped at the most recent maxPriceHistory changes.
	PriceHistory []PricePoint `bson:"price_history"`
	Details      *Details     `bson:"details,omitempty"`
	Bids         *ListingBids `bson:"bids,omitempty"`
	FirstSeenAt  time.Time    `bson:"first_seen_at"`
	LastSeenAt   time.Time    `bson:"last_seen_at"`
}

// UpsertListings stores listings returned by a search made at seenAt. It is
// safe to repeat and to run from several processes: a listing already stored
// with the same or a later last_seen_at is left alone, so a slow scraper
// cannot roll a listing back to older data. When some listings fail, the
// others are still stored and the error is a *BatchError[string] naming the
// failed item IDs.
func (s *Store) UpsertListings(ctx context.Context, seenAt time.Time, listings []SeenListing) error {
	if len(listings) == 0 {
		return nil
	}
	if seenAt.IsZero() {
		return errors.New("upsert listings: seenAt is required")
	}
	seenAt = seenAt.UTC().Truncate(time.Millisecond)
	listings = lastByKey(listings, func(l SeenListing) string { return l.ID })
	ids := make([]string, 0, len(listings))
	models := make([]mongo.WriteModel, 0, len(listings))
	for _, listing := range listings {
		if listing.ID == "" {
			return errors.New("upsert listings: listing without ID")
		}
		if listing.SellerID != nil && *listing.SellerID <= 0 {
			listing.SellerID = nil // like UpsertSellers: no seller ID means no seller
		}
		update, err := listingUpdate(listing, seenAt)
		if err != nil {
			return fmt.Errorf("upsert listing %s: %w", listing.ID, err)
		}
		ids = append(ids, listing.ID)
		models = append(models, mongo.NewUpdateOneModel().SetFilter(staleGuard(listing.ID, seenAt)).SetUpdate(update).SetUpsert(true))
	}
	if err := upsertSkippingStale(ctx, s.listings(), s.hooks, seenAt, ids, models); err != nil {
		return fmt.Errorf("upsert listings: %w", err)
	}
	return nil
}

// listingUpdate builds an update pipeline. A pipeline can append to
// price_history only when the price changed, in the same atomic write. Inside a
// pipeline a string starting with "$" is a field reference, so every value from
// Marktplaats is wrapped in $literal.
func listingUpdate(listing SeenListing, seenAt time.Time) (mongo.Pipeline, error) {
	encoded, err := bson.Marshal(listing)
	if err != nil {
		return nil, err
	}
	elements, err := bson.Raw(encoded).Elements()
	if err != nil {
		return nil, err
	}
	set := bson.D{}
	if len(listing.Raw) == 0 {
		set = append(set, bson.E{Key: "raw", Value: nil})
	}
	for _, element := range elements {
		if element.Key() == "_id" {
			continue
		}
		set = append(set, bson.E{Key: element.Key(), Value: bson.D{{Key: "$literal", Value: element.Value()}}})
	}
	history := any(bson.D{{Key: "$ifNull", Value: bson.A{"$price_history", bson.A{}}}})
	if listing.PriceCents != nil {
		price := *listing.PriceCents
		history = bson.D{{Key: "$let", Value: bson.D{
			{Key: "vars", Value: bson.D{{Key: "h", Value: history}}},
			{Key: "in", Value: bson.D{{Key: "$cond", Value: bson.D{
				{Key: "if", Value: bson.D{{Key: "$eq", Value: bson.A{bson.D{{Key: "$last", Value: "$$h.price_cents"}}, price}}}},
				{Key: "then", Value: "$$h"},
				{Key: "else", Value: bson.D{{Key: "$slice", Value: bson.A{
					bson.D{{Key: "$concatArrays", Value: bson.A{"$$h", bson.A{bson.D{{Key: "price_cents", Value: price}, {Key: "seen_at", Value: seenAt}}}}}},
					-maxPriceHistory,
				}}}},
			}}}},
		}}}
	}
	set = append(set,
		bson.E{Key: "schema_version", Value: schemaVersion},
		bson.E{Key: "price_history", Value: history},
		bson.E{Key: "first_seen_at", Value: bson.D{{Key: "$ifNull", Value: bson.A{"$first_seen_at", seenAt}}}},
		bson.E{Key: "last_seen_at", Value: seenAt},
	)
	return mongo.Pipeline{{{Key: "$set", Value: set}}}, nil
}

// SetListingDetails stores what the listing page showed. Details checked
// before the ones already stored are skipped. It returns ErrNotFound when no
// search has stored the listing yet.
func (s *Store) SetListingDetails(ctx context.Context, id string, details Details) error {
	if details.CheckedAt.IsZero() {
		return errors.New("set listing details: CheckedAt is required")
	}
	details.CheckedAt = details.CheckedAt.UTC().Truncate(time.Millisecond)
	if err := updateUnlessStale(ctx, s.listings(), s.hooks, id, "details", details, details.CheckedAt); err != nil {
		return fmt.Errorf("set listing %s details: %w", id, err)
	}
	return nil
}

// SetListingBids stores the bids the listing page showed. Bids read before
// the ones already stored are skipped. It returns ErrNotFound when no search
// has stored the listing (or its seller objected meanwhile and it is gone).
func (s *Store) SetListingBids(ctx context.Context, id string, bids ListingBids) error {
	if bids.CheckedAt.IsZero() {
		return errors.New("set listing bids: CheckedAt is required")
	}
	bids.CheckedAt = bids.CheckedAt.UTC().Truncate(time.Millisecond)
	if bids.Bids == nil {
		bids.Bids = []BidPoint{}
	}
	if err := updateUnlessStale(ctx, s.listings(), s.hooks, id, "bids", bids, bids.CheckedAt); err != nil {
		return fmt.Errorf("set listing %s bids: %w", id, err)
	}
	return nil
}

// FindListingBids returns the stored bids of the listings in ids that have
// them, keyed by item ID.
func (s *Store) FindListingBids(ctx context.Context, ids []string) (map[string]ListingBids, error) {
	type withBids struct {
		ID   string       `bson:"_id"`
		Bids *ListingBids `bson:"bids"`
	}
	found, err := findListings(ctx, s, ids, bson.D{{Key: "bids", Value: 1}}, func(l withBids) string { return l.ID })
	if err != nil {
		return nil, err
	}
	out := make(map[string]ListingBids, len(found))
	for id, l := range found {
		if l.Bids != nil {
			out[id] = *l.Bids
		}
	}
	return out, nil
}

// FindListings returns the stored listings for ids, keyed by item ID. IDs that
// are not stored are absent from the map: Postgres can point to a listing
// before (or without) it being in MongoDB.
func (s *Store) FindListings(ctx context.Context, ids []string) (map[string]Listing, error) {
	return findListings(ctx, s, ids, nil, func(l Listing) string { return l.ID })
}

// ListingSummary is a stored listing without its raw response, price history
// and listing-page details: what a search returned, which is enough to
// classify, compare and sort all of a watch's listings. Raw is always nil.
// The scam score of the listings actually shown also needs their Details and
// sellers; read those for that page only.
type ListingSummary struct {
	SeenListing   `bson:",inline"`
	SchemaVersion int       `bson:"schema_version"`
	FirstSeenAt   time.Time `bson:"first_seen_at"`
	LastSeenAt    time.Time `bson:"last_seen_at"`
}

// summaryProjection leaves out the large fields a ListingSummary does not
// have, so loading thousands of listings for a watch stays cheap.
var summaryProjection = bson.D{{Key: "raw", Value: 0}, {Key: "price_history", Value: 0}, {Key: "details", Value: 0}, {Key: "bids", Value: 0}}

// FindListingSummaries is FindListings without what a ListingSummary leaves
// out, for loading every listing of a watch at once.
func (s *Store) FindListingSummaries(ctx context.Context, ids []string) (map[string]ListingSummary, error) {
	return findListings(ctx, s, ids, summaryProjection, func(l ListingSummary) string { return l.ID })
}

// FindPriceHistories returns the price history of each stored listing in ids,
// oldest first, and nothing else: charting thousands of listings over time
// needs only that. IDs that are not stored are absent from the map.
func (s *Store) FindPriceHistories(ctx context.Context, ids []string) (map[string][]PricePoint, error) {
	type history struct {
		ID           string       `bson:"_id"`
		PriceHistory []PricePoint `bson:"price_history"`
	}
	found, err := findListings(ctx, s, ids, bson.D{{Key: "price_history", Value: 1}}, func(h history) string { return h.ID })
	if err != nil {
		return nil, err
	}
	out := make(map[string][]PricePoint, len(found))
	for id, h := range found {
		out[id] = h.PriceHistory
	}
	return out, nil
}

func findListings[T any](ctx context.Context, s *Store, ids []string, projection bson.D, id func(T) string) (map[string]T, error) {
	out := make(map[string]T, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	opts := options.Find()
	if projection != nil {
		opts.SetProjection(projection)
	}
	cursor, err := s.listings().Find(ctx, bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: ids}}}}, opts)
	if err != nil {
		return nil, fmt.Errorf("find listings: %w", err)
	}
	var listings []T
	if err = cursor.All(ctx, &listings); err != nil {
		return nil, fmt.Errorf("read listings: %w", err)
	}
	for _, listing := range listings {
		out[id(listing)] = listing
	}
	return out, nil
}

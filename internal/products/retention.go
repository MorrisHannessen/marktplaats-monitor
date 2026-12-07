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

// What the privacy policy promises about sellers' data: listings and sellers
// not seen for a while are deleted, and a seller who objects is deleted
// completely (docs/LEGITIMATE-INTEREST.md). Deleting needs the remove
// privilege, which only the migrate user has, so these run from the
// prune-listings and forget-seller commands, never from the app.

// ListingIDsSeenBefore returns the IDs of the listings last seen before
// before. A listing without a last_seen_at date is not returned.
func (s *Store) ListingIDsSeenBefore(ctx context.Context, before time.Time) ([]string, error) {
	return distinctIDs[string](ctx, s.listings(), bson.D{{Key: "last_seen_at", Value: bson.D{{Key: "$lt", Value: before}}}})
}

// DeleteListingsSeenBefore deletes the listings with ids that are still last
// seen before before, so one seen again in the meantime stays. It returns how
// many it deleted.
func (s *Store) DeleteListingsSeenBefore(ctx context.Context, ids []string, before time.Time) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	result, err := s.listings().DeleteMany(ctx, bson.D{
		{Key: "_id", Value: bson.D{{Key: "$in", Value: ids}}},
		{Key: "last_seen_at", Value: bson.D{{Key: "$lt", Value: before}}},
	})
	if err != nil {
		return 0, fmt.Errorf("delete listings: %w", err)
	}
	return result.DeletedCount, nil
}

// SellerIDsOfListings returns the sellers of the stored listings with ids.
func (s *Store) SellerIDsOfListings(ctx context.Context, ids []string) ([]int64, error) {
	if len(ids) == 0 {
		return []int64{}, nil
	}
	values, err := s.listings().Distinct(ctx, "seller_id", bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: ids}}}}).Raw()
	if err != nil {
		return nil, fmt.Errorf("sellers of listings: %w", err)
	}
	return int64s(values)
}

// DeleteSellersSeenBefore deletes the sellers last seen before before, except
// those in keep. It returns how many it deleted.
func (s *Store) DeleteSellersSeenBefore(ctx context.Context, before time.Time, keep []int64) (int64, error) {
	filter := bson.D{{Key: "last_seen_at", Value: bson.D{{Key: "$lt", Value: before}}}}
	if len(keep) > 0 {
		filter = append(filter, bson.E{Key: "_id", Value: bson.D{{Key: "$nin", Value: keep}}})
	}
	result, err := s.sellers().DeleteMany(ctx, filter)
	if err != nil {
		return 0, fmt.Errorf("delete sellers: %w", err)
	}
	return result.DeletedCount, nil
}

// ListingIDsOfSeller returns the IDs of the stored listings of a seller.
func (s *Store) ListingIDsOfSeller(ctx context.Context, sellerID int64) ([]string, error) {
	return distinctIDs[string](ctx, s.listings(), bson.D{{Key: "seller_id", Value: sellerID}})
}

// SellerOfListing returns the seller of a stored listing, or ErrNotFound when
// the listing isn't stored or shows no seller.
func (s *Store) SellerOfListing(ctx context.Context, itemID string) (int64, error) {
	var listing struct {
		SellerID *int64 `bson:"seller_id"`
	}
	err := s.listings().FindOne(ctx, bson.D{{Key: "_id", Value: itemID}}, options.FindOne().SetProjection(bson.D{{Key: "seller_id", Value: 1}})).Decode(&listing)
	if errors.Is(err, mongo.ErrNoDocuments) || err == nil && listing.SellerID == nil {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("find listing: %w", err)
	}
	return *listing.SellerID, nil
}

// SellerName returns the name of a stored seller, or "" when there is none.
func (s *Store) SellerName(ctx context.Context, sellerID int64) (string, error) {
	var seller struct {
		Name string `bson:"name"`
	}
	err := s.sellers().FindOne(ctx, bson.D{{Key: "_id", Value: sellerID}}, options.FindOne().SetProjection(bson.D{{Key: "name", Value: 1}})).Decode(&seller)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("find seller: %w", err)
	}
	return seller.Name, nil
}

// Forgotten is what ForgetSeller deleted from MongoDB.
type Forgotten struct {
	Listings int64
	Seller   bool
	// Searches is how many stored searches had one of the listings in their
	// item_ids, which ForgetSeller took out.
	Searches int64
}

// ForgetSeller deletes a seller, the listings with ids (theirs), and takes
// those listings out of the stored searches. The searches go first, then the
// listings, then the seller: when it stops halfway, running it again still
// finds every listing ID through the seller.
func (s *Store) ForgetSeller(ctx context.Context, sellerID int64, ids []string) (Forgotten, error) {
	var out Forgotten
	if len(ids) > 0 {
		searches, err := s.searches().UpdateMany(ctx, searchesWith(ids),
			bson.D{{Key: "$pull", Value: bson.D{{Key: "item_ids", Value: bson.D{{Key: "$in", Value: ids}}}}}})
		if err != nil {
			return out, fmt.Errorf("take listings out of searches: %w", err)
		}
		out.Searches = searches.ModifiedCount
	}
	listings, err := s.listings().DeleteMany(ctx, listingsOf(sellerID, ids))
	if err != nil {
		return out, fmt.Errorf("delete listings: %w", err)
	}
	out.Listings = listings.DeletedCount
	seller, err := s.sellers().DeleteOne(ctx, bson.D{{Key: "_id", Value: sellerID}})
	if err != nil {
		return out, fmt.Errorf("delete seller: %w", err)
	}
	out.Seller = seller.DeletedCount > 0
	return out, nil
}

// CountSeller says what ForgetSeller would delete, without deleting it.
func (s *Store) CountSeller(ctx context.Context, sellerID int64, ids []string) (Forgotten, error) {
	var out Forgotten
	var err error
	if len(ids) > 0 {
		if out.Searches, err = s.searches().CountDocuments(ctx, searchesWith(ids)); err != nil {
			return out, fmt.Errorf("count searches: %w", err)
		}
	}
	if out.Listings, err = s.listings().CountDocuments(ctx, listingsOf(sellerID, ids)); err != nil {
		return out, fmt.Errorf("count listings: %w", err)
	}
	sellers, err := s.sellers().CountDocuments(ctx, bson.D{{Key: "_id", Value: sellerID}})
	if err != nil {
		return out, fmt.Errorf("count sellers: %w", err)
	}
	out.Seller = sellers > 0
	return out, nil
}

func searchesWith(ids []string) bson.D {
	return bson.D{{Key: "item_ids", Value: bson.D{{Key: "$in", Value: ids}}}}
}

func listingsOf(sellerID int64, ids []string) bson.D {
	return bson.D{{Key: "$or", Value: bson.A{
		bson.D{{Key: "seller_id", Value: sellerID}},
		bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: nonNil(ids)}}}},
	}}}
}

func nonNil(ids []string) []string {
	if ids == nil {
		return []string{}
	}
	return ids
}

// distinctIDs returns the _id of every document in collection that matches
// filter, reading only the index when there is one.
func distinctIDs[T any](ctx context.Context, collection *mongo.Collection, filter bson.D) ([]T, error) {
	cursor, err := collection.Find(ctx, filter, options.Find().SetProjection(bson.D{{Key: "_id", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("find %s: %w", collection.Name(), err)
	}
	defer cursor.Close(ctx)
	ids := []T{}
	for cursor.Next(ctx) {
		var doc struct {
			ID T `bson:"_id"`
		}
		if err := cursor.Decode(&doc); err != nil {
			return nil, fmt.Errorf("read %s: %w", collection.Name(), err)
		}
		ids = append(ids, doc.ID)
	}
	if err := cursor.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", collection.Name(), err)
	}
	return ids, nil
}

// int64s reads the result of a Distinct on seller_id, skipping nulls.
func int64s(values bson.RawArray) ([]int64, error) {
	elements, err := values.Values()
	if err != nil {
		return nil, err
	}
	out := make([]int64, 0, len(elements))
	for _, value := range elements {
		switch value.Type {
		case bson.TypeInt64:
			out = append(out, value.Int64())
		case bson.TypeInt32:
			out = append(out, int64(value.Int32()))
		}
	}
	return out, nil
}

// retentionIndexes are the indexes the deletes above need, so none of them
// reads a whole collection.
var retentionIndexes = []struct {
	collection string
	model      mongo.IndexModel
}{
	{listingsCollection, mongo.IndexModel{Keys: bson.D{{Key: "last_seen_at", Value: 1}}}},
	{listingsCollection, mongo.IndexModel{Keys: bson.D{{Key: "seller_id", Value: 1}}}},
	{sellersCollection, mongo.IndexModel{Keys: bson.D{{Key: "last_seen_at", Value: 1}}}},
}

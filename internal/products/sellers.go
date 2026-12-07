package products

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

// SeenSeller is the seller information a search result carried.
type SeenSeller struct {
	ID       int64  `bson:"_id"`
	Name     string `bson:"name"`
	Verified bool   `bson:"verified"`
	// ShowsWebsite means the seller shows a company website. Whether a
	// listing is an Admarkt advert belongs to the listing (its ID starts with
	// "a"), not to the seller, who can have both kinds.
	ShowsWebsite bool `bson:"shows_website"`
}

// Profile comes from the seller profile page.
type Profile struct {
	BankVerified  bool      `bson:"bank_verified"`
	PhoneVerified bool      `bson:"phone_verified"`
	IDVerified    bool      `bson:"id_verified"`
	Reviews       int       `bson:"reviews"`
	Rating        float64   `bson:"rating"`
	Raw           bson.Raw  `bson:"raw,omitempty"`
	CheckedAt     time.Time `bson:"checked_at"`
}

// Seller is a stored seller.
type Seller struct {
	SeenSeller    `bson:",inline"`
	SchemaVersion int       `bson:"schema_version"`
	Profile       *Profile  `bson:"profile,omitempty"`
	FirstSeenAt   time.Time `bson:"first_seen_at"`
	LastSeenAt    time.Time `bson:"last_seen_at"`
}

// UpsertSellers stores the sellers of listings returned by a search made at
// seenAt. Like UpsertListings it is safe to repeat, skips sellers stored by a
// search that is not older, and reports failed sellers as a
// *BatchError[int64]. Sellers without an ID (listings that show none) are
// skipped.
func (s *Store) UpsertSellers(ctx context.Context, seenAt time.Time, sellers []SeenSeller) error {
	if len(sellers) == 0 {
		return nil
	}
	if seenAt.IsZero() {
		return errors.New("upsert sellers: seenAt is required")
	}
	seenAt = seenAt.UTC().Truncate(time.Millisecond)
	sellers = lastByKey(sellers, func(s SeenSeller) int64 { return s.ID })
	ids := make([]int64, 0, len(sellers))
	models := make([]mongo.WriteModel, 0, len(sellers))
	for _, seller := range sellers {
		if seller.ID <= 0 {
			continue
		}
		update := bson.D{
			{Key: "$set", Value: bson.D{
				{Key: "name", Value: seller.Name},
				{Key: "verified", Value: seller.Verified},
				{Key: "shows_website", Value: seller.ShowsWebsite},
				{Key: "schema_version", Value: schemaVersion},
				{Key: "last_seen_at", Value: seenAt},
			}},
			{Key: "$setOnInsert", Value: bson.D{{Key: "first_seen_at", Value: seenAt}}},
		}
		ids = append(ids, seller.ID)
		models = append(models, mongo.NewUpdateOneModel().SetFilter(staleGuard(seller.ID, seenAt)).SetUpdate(update).SetUpsert(true))
	}
	if len(models) == 0 {
		return nil
	}
	if err := upsertSkippingStale(ctx, s.sellers(), s.hooks, seenAt, ids, models); err != nil {
		return fmt.Errorf("upsert sellers: %w", err)
	}
	return nil
}

// SetSellerProfile stores what the seller profile page showed. Profiles
// checked before the one already stored are skipped. It returns ErrNotFound
// when no search has stored the seller yet.
func (s *Store) SetSellerProfile(ctx context.Context, id int64, profile Profile) error {
	if profile.CheckedAt.IsZero() {
		return errors.New("set seller profile: CheckedAt is required")
	}
	profile.CheckedAt = profile.CheckedAt.UTC().Truncate(time.Millisecond)
	if err := updateUnlessStale(ctx, s.sellers(), s.hooks, id, "profile", profile, profile.CheckedAt); err != nil {
		return fmt.Errorf("set seller %d profile: %w", id, err)
	}
	return nil
}

// FindSellers returns the stored sellers for ids, keyed by seller ID. IDs that
// are not stored are absent from the map.
func (s *Store) FindSellers(ctx context.Context, ids []int64) (map[int64]Seller, error) {
	out := make(map[int64]Seller, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	cursor, err := s.sellers().Find(ctx, bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: ids}}}})
	if err != nil {
		return nil, fmt.Errorf("find sellers: %w", err)
	}
	var sellers []Seller
	if err = cursor.All(ctx, &sellers); err != nil {
		return nil, fmt.Errorf("read sellers: %w", err)
	}
	for _, seller := range sellers {
		out[seller.ID] = seller
	}
	return out, nil
}

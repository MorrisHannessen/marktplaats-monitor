package store

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/products"
)

// What Marktplaats returns lives in MongoDB (internal/products): one listing
// document per item and one seller document per seller, shared by every
// watch. Postgres keeps what differs per watch, such as the price this watch
// last saw and the distance from its postcode. These functions translate
// between the documents and Product.

// seenListing is the listing document a search result becomes.
func seenListing(p marktplaats.Product) (products.SeenListing, error) {
	l := products.SeenListing{
		ID: p.ID, Title: p.Title, Summary: p.Description, URL: p.URL, PriceCents: p.PriceCents, PriceType: p.PriceType,
		CategoryID: p.CategoryID, City: p.City, Latitude: p.Latitude, Longitude: p.Longitude, CountryLevel: p.CountryLevel,
		Abroad: p.Abroad, Reserved: p.Reserved, Promoted: p.Promoted, Delivery: p.Delivery,
		Attributes: make([]products.Attribute, 0, len(p.Attributes)), ImageURLs: p.ImageURLs,
	}
	for _, a := range p.Attributes {
		l.Attributes = append(l.Attributes, products.Attribute{Key: a.Key, Value: a.Value})
	}
	if l.ImageURLs == nil {
		l.ImageURLs = []string{}
		if p.ImageURL != "" {
			l.ImageURLs = []string{p.ImageURL}
		}
	}
	if p.Seller.ID > 0 {
		l.SellerID = &p.Seller.ID
	}
	if len(p.Raw) > 0 {
		raw, err := products.RawFromJSON(p.Raw)
		if err != nil {
			return l, fmt.Errorf("listing %s: %w", p.ID, err)
		}
		l.Raw = raw
	}
	return l, nil
}

// storeProducts upserts the listings and sellers of a search made at seenAt.
func (s *Store) storeProducts(ctx context.Context, found []marktplaats.Product, seenAt time.Time) error {
	listings := make([]products.SeenListing, 0, len(found))
	sellers := []products.SeenSeller{}
	for _, p := range found {
		l, err := seenListing(p)
		if err != nil {
			return err
		}
		listings = append(listings, l)
		if p.Seller.ID > 0 {
			sellers = append(sellers, products.SeenSeller{ID: p.Seller.ID, Name: p.Seller.Name, Verified: p.Seller.Verified, ShowsWebsite: p.ShowsWebsite})
		}
	}
	if err := s.Mongo.UpsertSellers(ctx, seenAt, sellers); err != nil {
		return err
	}
	return s.Mongo.UpsertListings(ctx, seenAt, listings)
}

// productFrom builds a Product from a stored listing and, when known, its
// seller. The distance and the price as one watch saw it come from Postgres;
// see withWatchView.
func productFrom(l products.SeenListing, seller *products.Seller) marktplaats.Product {
	p := marktplaats.Product{
		ID: l.ID, Title: l.Title, Description: l.Summary, URL: l.URL, PriceCents: l.PriceCents, PriceType: l.PriceType,
		City: l.City, CategoryID: l.CategoryID, Reserved: l.Reserved, Promoted: l.Promoted, Delivery: l.Delivery,
		Abroad: l.Abroad, Latitude: l.Latitude, Longitude: l.Longitude, CountryLevel: l.CountryLevel,
		ImageURLs: l.ImageURLs, Attributes: make([]marktplaats.Attribute, 0, len(l.Attributes)),
	}
	for _, a := range l.Attributes {
		p.Attributes = append(p.Attributes, marktplaats.Attribute{Key: a.Key, Value: a.Value})
	}
	if len(l.ImageURLs) > 0 {
		if _, err := marktplaats.PhotoURL(l.ImageURLs[0], marktplaats.PhotoHashSize); err == nil {
			p.ImageURL = l.ImageURLs[0]
		}
	}
	if l.SellerID != nil {
		p.Seller.ID = *l.SellerID
		p.Seller.Business = strings.HasPrefix(l.ID, "a")
	}
	if seller != nil {
		p.Seller.Name, p.Seller.Verified, p.ShowsWebsite = seller.Name, seller.Verified, seller.ShowsWebsite
		p.Seller.Business = p.Seller.Business || seller.ShowsWebsite
	}
	return p
}

// withWatchView sets what this watch saw: the price and price type of its last
// search, and the distance from its postcode.
func withWatchView(p marktplaats.Product, price *int64, priceType string, distance *int32) marktplaats.Product {
	p.PriceCents, p.PriceType, p.DistanceMeters = price, priceType, nil
	if distance != nil {
		d := int(*distance)
		p.DistanceMeters = &d
	}
	return p
}

// loadProducts reads the listings for ids from MongoDB. With sellers, the
// seller name and badges are filled in too, which costs a second query.
// Listings MongoDB does not have are left out: Postgres can name a listing
// before its document was written, or after a failed write.
func (s *Store) loadProducts(ctx context.Context, ids []string, sellers bool) (map[string]marktplaats.Product, error) {
	summaries, err := s.Mongo.FindListingSummaries(ctx, ids)
	if err != nil {
		return nil, err
	}
	known := map[int64]products.Seller{}
	if sellers {
		if known, err = s.findSellers(ctx, slices.Collect(maps.Values(summaries))); err != nil {
			return nil, err
		}
	}
	out := make(map[string]marktplaats.Product, len(summaries))
	for id, l := range summaries {
		out[id] = productFrom(l.SeenListing, sellerOf(l.SeenListing, known))
	}
	return out, nil
}

func (s *Store) findSellers(ctx context.Context, listings []products.ListingSummary) (map[int64]products.Seller, error) {
	ids := []int64{}
	for _, l := range listings {
		if l.SellerID != nil && !slices.Contains(ids, *l.SellerID) {
			ids = append(ids, *l.SellerID)
		}
	}
	return s.Mongo.FindSellers(ctx, ids)
}

func sellerOf(l products.SeenListing, sellers map[int64]products.Seller) *products.Seller {
	if l.SellerID == nil {
		return nil
	}
	if seller, ok := sellers[*l.SellerID]; ok {
		return &seller
	}
	return nil
}

// LogSearch records a search in MongoDB: what was asked and which listings
// came back, in order.
func (s *Store) LogSearch(ctx context.Context, search marktplaats.SearchConfig, result marktplaats.SearchResult, fetchedAt time.Time) error {
	ids := make([]string, 0, len(result.Products))
	for _, p := range result.Products {
		ids = append(ids, p.ID)
	}
	_, err := s.Mongo.InsertSearch(ctx, products.Search{
		ID: bson.NewObjectID(), WatchID: s.WatchID, ScraperID: s.ScraperID, Params: search.Values(),
		FetchedAt: fetchedAt, Total: result.Total, ItemIDs: ids,
	})
	return err
}

package store

import (
	"context"
	"errors"
	"slices"
	"time"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/deals"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/products"
	"marktplaats-monitor/internal/scam"
)

// The scam checks of a listing are split by where the data comes from: the
// listing page (Details) and the seller profile are Marktplaats data and live
// on their MongoDB documents; the photo comparison and the AI verdict are ours
// and live in Postgres.

type listingChecks struct {
	listing *marktplaats.ListingCheck
	seller  *marktplaats.SellerCheck
	ai      *scam.AICheck
}

// checksFor loads the checks of every product, keyed by item ID, and the
// stored sellers of those products.
func (s *Store) checksFor(ctx context.Context, found []marktplaats.Product) (map[string]listingChecks, map[int64]products.Seller, error) {
	ids, sellerIDs := []string{}, []int64{}
	for _, p := range found {
		if !slices.Contains(ids, p.ID) {
			ids = append(ids, p.ID)
		}
		if p.Seller.ID > 0 && !slices.Contains(sellerIDs, p.Seller.ID) {
			sellerIDs = append(sellerIDs, p.Seller.ID)
		}
	}
	listings, err := s.Mongo.FindListings(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	sellers, err := s.Mongo.FindSellers(ctx, sellerIDs)
	if err != nil {
		return nil, nil, err
	}
	photoRows, err := s.Queries.PhotoChecks(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	photoChecks := map[string]db.PhotoCheck{}
	matched := []string{}
	for _, row := range photoRows {
		photoChecks[row.ItemID] = row
		matched = append(matched, row.MatchedItemIds...)
	}
	matches, err := s.photoMatches(ctx, matched)
	if err != nil {
		return nil, nil, err
	}
	aiRows, err := s.Queries.AIChecks(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	out := make(map[string]listingChecks, len(found))
	for _, p := range found {
		var c listingChecks
		if l, ok := listings[p.ID]; ok && l.Details != nil {
			c.listing = listingCheckFrom(*l.Details)
			if row, ok := photoChecks[p.ID]; ok {
				c.listing.PhotosChecked = int(row.PhotosChecked)
				for _, id := range row.MatchedItemIds {
					if m, ok := matches[id]; ok {
						c.listing.PhotoMatches = append(c.listing.PhotoMatches, m)
					}
				}
			}
		}
		if seller, ok := sellers[p.Seller.ID]; ok && seller.Profile != nil {
			c.seller = sellerCheckFrom(*seller.Profile)
		}
		out[p.ID] = c
	}
	for _, row := range aiRows {
		c := out[row.ItemID]
		c.ai = aiCheckFrom(row)
		out[row.ItemID] = c
	}
	return out, sellers, nil
}

// photoMatches describes the listings whose photos matched, from MongoDB.
func (s *Store) photoMatches(ctx context.Context, ids []string) (map[string]marktplaats.PhotoMatch, error) {
	listings, err := s.Mongo.FindListingSummaries(ctx, ids)
	if err != nil {
		return nil, err
	}
	sellerList := make([]products.ListingSummary, 0, len(listings))
	for _, l := range listings {
		sellerList = append(sellerList, l)
	}
	sellers, err := s.findSellers(ctx, sellerList)
	if err != nil {
		return nil, err
	}
	out := make(map[string]marktplaats.PhotoMatch, len(listings))
	for id, l := range listings {
		m := marktplaats.PhotoMatch{ItemID: id, Title: l.Title, URL: l.URL, SeenMS: l.LastSeenAt.UnixMilli()}
		if seller := sellerOf(l.SeenListing, sellers); seller != nil {
			m.SellerID, m.SellerName = seller.ID, seller.Name
		} else if l.SellerID != nil {
			m.SellerID = *l.SellerID
		}
		out[id] = m
	}
	return out, nil
}

// Checks returns the listing, seller and AI checks of p, nil where there is
// none yet.
func (s *Store) Checks(ctx context.Context, p marktplaats.Product) (*marktplaats.ListingCheck, *marktplaats.SellerCheck, *scam.AICheck, error) {
	checks, _, err := s.checksFor(ctx, []marktplaats.Product{p})
	if err != nil {
		return nil, nil, nil, err
	}
	c := checks[p.ID]
	return c.listing, c.seller, c.ai, nil
}

// WithChecks loads the checks of the deals, fills in their sellers and
// recomputes their scam scores, with the reasons in lang.
func (s *Store) WithChecks(ctx context.Context, deals []deals.Deal, lang i18n.Lang) error {
	found := make([]marktplaats.Product, 0, len(deals))
	for _, d := range deals {
		found = append(found, d.Product)
	}
	checks, sellers, err := s.checksFor(ctx, found)
	if err != nil {
		return err
	}
	for i := range deals {
		d := &deals[i]
		if seller, ok := sellers[d.Product.Seller.ID]; ok {
			d.Product.Seller.Name, d.Product.Seller.Verified, d.Product.ShowsWebsite = seller.Name, seller.Verified, seller.ShowsWebsite
			d.Product.Seller.Business = d.Product.Seller.Business || seller.ShowsWebsite
		}
		c := checks[d.Product.ID]
		d.ListingCheck, d.SellerCheck, d.AICheck = c.listing, c.seller, c.ai
		d.Scam = scam.AssessScam(d.Product, c.listing, c.seller, c.ai, d.MedianCents, lang)
	}
	return nil
}

func listingCheckFrom(d products.Details) *marktplaats.ListingCheck {
	c := &marktplaats.ListingCheck{
		ActiveYears: d.SellerActiveYears, Business: d.SellerBusiness, Description: d.Description, Images: d.ImageCount,
		CheckedMS: d.CheckedAt.UnixMilli(), ImageURLs: d.ImageURLs, Views: d.Views, Favorites: d.Favorites,
		BuyerProtection: d.BuyerProtection, BuyItNow: d.BuyItNow, CountryLevel: d.CountryLevel,
	}
	if len(c.ImageURLs) == 0 {
		c.ImageURLs = nil
	}
	if d.PostedAt != nil {
		c.PostedMS = d.PostedAt.UnixMilli()
	}
	return c
}

func detailsFrom(c marktplaats.ListingCheck) products.Details {
	d := products.Details{
		Description: c.Description, ImageURLs: c.ImageURLs, ImageCount: c.Images, CountryLevel: c.CountryLevel,
		Views: c.Views, Favorites: c.Favorites, BuyerProtection: c.BuyerProtection, BuyItNow: c.BuyItNow,
		SellerActiveYears: c.ActiveYears, SellerBusiness: c.Business, CheckedAt: time.UnixMilli(c.CheckedMS),
	}
	if d.ImageURLs == nil {
		d.ImageURLs = []string{}
	}
	if c.PostedMS > 0 {
		d.PostedAt = timePtr(time.UnixMilli(c.PostedMS))
	}
	return d
}

func sellerCheckFrom(p products.Profile) *marktplaats.SellerCheck {
	return &marktplaats.SellerCheck{BankVerified: p.BankVerified, PhoneVerified: p.PhoneVerified, IDVerified: p.IDVerified, Reviews: p.Reviews, Rating: p.Rating, CheckedMS: p.CheckedAt.UnixMilli()}
}

// aiCheckFrom cleans the AI's words again, so a check stored before #114
// shows no links or contact details either.
func aiCheckFrom(row db.AICheck) *scam.AICheck {
	c := scam.CleanAICheck(scam.AICheck{
		Percent: int(row.Percent), Verdict: row.Verdict, Summary: row.Summary, Reasons: row.Reasons, AIWritten: row.AIWritten,
		OddDetails: row.OddDetails, PriceCents: row.PriceCents, Complete: row.Complete, Model: row.Model, CheckedMS: row.CheckedAt.UnixMilli(),
	})
	return &c
}

// SaveListingCheck stores what the listing page showed on the listing's
// document, and the photo comparison in Postgres. A seller who objected
// meanwhile (forget-seller) gets nothing back: their listing is gone from
// MongoDB, and Postgres skips them.
func (s *Store) SaveListingCheck(ctx context.Context, p marktplaats.Product, c marktplaats.ListingCheck) error {
	itemID := p.ID
	if err := s.Mongo.SetListingDetails(ctx, itemID, detailsFrom(c)); err != nil && !errors.Is(err, products.ErrNotFound) {
		return err
	}
	matched := make([]string, 0, len(c.PhotoMatches))
	for _, m := range c.PhotoMatches {
		matched = append(matched, m.ItemID)
	}
	return s.Queries.SavePhotoCheck(ctx, db.SavePhotoCheckParams{ItemID: itemID, PhotosChecked: int32(c.PhotosChecked), MatchedItemIds: matched, CheckedAt: time.UnixMilli(c.CheckedMS), SellerID: sellerParam(p)})
}

func (s *Store) SaveSellerCheck(ctx context.Context, sellerID int64, c marktplaats.SellerCheck) error {
	profile := products.Profile{BankVerified: c.BankVerified, PhoneVerified: c.PhoneVerified, IDVerified: c.IDVerified, Reviews: c.Reviews, Rating: c.Rating, CheckedAt: time.UnixMilli(c.CheckedMS)}
	if err := s.Mongo.SetSellerProfile(ctx, sellerID, profile); err != nil && !errors.Is(err, products.ErrNotFound) {
		return err
	}
	return nil
}

// SaveAICheck saves the AI check of p, unless its seller objected meanwhile.
func (s *Store) SaveAICheck(ctx context.Context, p marktplaats.Product, c scam.AICheck) error {
	reasons, odd := c.Reasons, c.OddDetails
	if reasons == nil {
		reasons = []string{}
	}
	if odd == nil {
		odd = []string{}
	}
	return s.Queries.SaveAICheck(ctx, db.SaveAICheckParams{
		ItemID: p.ID, SellerID: sellerParam(p), Percent: int32(c.Percent), Verdict: c.Verdict, Summary: c.Summary, Reasons: reasons, OddDetails: odd,
		AIWritten: c.AIWritten, PriceCents: c.PriceCents, Complete: c.Complete, Model: c.Model, CheckedAt: time.UnixMilli(c.CheckedMS),
	})
}

func (s *Store) AICheck(ctx context.Context, itemID string) (*scam.AICheck, error) {
	rows, err := s.Queries.AIChecks(ctx, []string{itemID})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return aiCheckFrom(rows[0]), nil
}

// sellerParam is p's seller for a query, nil when the search didn't say.
func sellerParam(p marktplaats.Product) *int64 {
	if p.Seller.ID > 0 {
		return &p.Seller.ID
	}
	return nil
}

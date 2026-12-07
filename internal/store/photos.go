package store

import (
	"context"
	_ "image/png"
	"time"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/scam"
)

// MatchPhotos finds other sellers' listings that used the same photo, then
// remembers this listing's photos for later matches.
func (s *Store) MatchPhotos(ctx context.Context, p marktplaats.Product, hashes []uint64, now time.Time) ([]marktplaats.PhotoMatch, error) {
	if err := s.Queries.DeletePhotosSeenBefore(ctx, now.Add(-scam.PhotoRetention)); err != nil {
		return nil, err
	}
	matches := []marktplaats.PhotoMatch{}
	if len(hashes) == 0 {
		return matches, nil
	}
	rows, err := s.Queries.OtherListingPhotos(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	matched := []string{}
	seenAt := map[string]int64{}
	for _, row := range rows {
		// A seller relisting their own item with the same photos is normal.
		if seenAt[row.ItemID] != 0 || p.Seller.ID > 0 && row.SellerID != nil && *row.SellerID == p.Seller.ID {
			continue
		}
		for _, h := range hashes {
			if scam.SamePhoto(h, uint64(row.Dhash)) {
				seenAt[row.ItemID] = row.SeenAt.UnixMilli()
				matched = append(matched, row.ItemID)
				break
			}
		}
	}
	described, err := s.photoMatches(ctx, matched)
	if err != nil {
		return nil, err
	}
	for _, id := range matched {
		m, ok := described[id]
		if !ok {
			m = marktplaats.PhotoMatch{ItemID: id}
		}
		m.SeenMS = seenAt[id]
		matches = append(matches, m)
	}
	for _, h := range hashes {
		if err := s.Queries.SaveListingPhoto(ctx, db.SaveListingPhotoParams{ItemID: p.ID, Dhash: int64(h), SellerID: sellerParam(p), SeenAt: now}); err != nil {
			return nil, err
		}
	}
	return matches, nil
}

package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/db"
)

// What the app knows of a negotiation's listing (#133), from its own data:
// the watch's view of it, MongoDB's copy, and the bids the inbox reader read.
// Nothing here calls Marktplaats.
const (
	// ListingFresh is how recently the watch must have seen a listing for it
	// to count as open: every product is checked every few minutes, so one
	// not seen for longer may be sold. Older reads as unknown.
	ListingFresh = 45 * time.Minute
	// ReadBidsFresh is how long the bids the inbox reader read count.
	ReadBidsFresh = 30 * time.Minute
)

// ListingView is a listing as the app knows it now. Status is "open",
// "reserved", "gone" or "" (unknown); a sold listing reads as gone once its
// product no longer finds it, and as unknown until then.
type ListingView struct {
	Status      string
	PriceType   string
	AskingCents *int64
	// HighestBidCents and Bids: the bids on the listing, 0 when none are
	// known; OurBidCents our own highest.
	HighestBidCents int64
	Bids            int
	OurBidCents     int64
	// BidsRead: the bids are the inbox reader's fresh read, zero included,
	// not a price check's older one.
	BidsRead bool
}

// ListingNow reads what the app knows of negotiation id's listing now.
func (s *Store) ListingNow(ctx context.Context, id string, now time.Time) (ListingView, error) {
	if !uuidPattern.MatchString(id) {
		return ListingView{}, ErrNegotiationNotFound
	}
	row, err := s.Queries.ListingNow(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ListingView{}, ErrNegotiationNotFound
	}
	if err != nil {
		return ListingView{}, err
	}
	v := ListingView{PriceType: row.NegotiationPriceType}
	if !row.WatchKnown {
		v.Status = "gone"
		return v, nil
	}
	v.AskingCents = row.PriceCents
	if row.PriceType != "" {
		v.PriceType = row.PriceType
	}
	found, err := s.Mongo.FindListingSummaries(ctx, []string{row.ItemID})
	if err != nil {
		return ListingView{}, err
	}
	l, ok := found[row.ItemID]
	switch {
	case !ok:
		// The copy was forgotten (a seller's objection, its age), not the
		// listing: unknown.
	case l.Reserved:
		v.Status = "reserved"
	case row.LastSeenAt != nil && now.Sub(*row.LastSeenAt) <= ListingFresh:
		v.Status = "open"
	}
	if row.BidsReadAt != nil && now.Sub(*row.BidsReadAt) <= ReadBidsFresh {
		v.HighestBidCents, v.Bids, v.OurBidCents = valueOf(row.BidsHighestCents), int(valueOf(row.BidsCount)), valueOf(row.BidsOursCents)
		v.BidsRead = true
		return v, nil
	}
	// Not read by the inbox reader lately: the bids a price check read off
	// the listing page, and our own last bid.
	recent, err := s.RecentListingBids(ctx, []string{row.ItemID}, now.Add(-ListingBidsAge))
	if err != nil {
		return ListingView{}, err
	}
	for _, b := range recent[row.ItemID] {
		v.HighestBidCents = max(v.HighestBidCents, b.Cents)
		v.Bids++
	}
	v.OurBidCents = valueOf(row.LastBidCents)
	return v, nil
}

// maxBidCents is the most a stored bid can be (the columns' CHECK).
const maxBidCents = 10_000_000

// ListingBids are a listing's bids as the inbox reader read them.
type ListingBids struct {
	HighestCents, OursCents int64
	Bids                    int
}

// RecordListingBids keeps the bids the inbox reader read for negotiation
// id's listing, for the agent (#133).
func (s *Store) RecordListingBids(ctx context.Context, id string, b ListingBids, now time.Time) error {
	if !uuidPattern.MatchString(id) {
		return ErrNegotiationNotFound
	}
	// Someone else's bid can be anything: kept within what a price may be.
	b.HighestCents, b.OursCents = min(max(b.HighestCents, 0), maxBidCents), min(max(b.OursCents, 0), maxBidCents)
	count := int32(min(max(b.Bids, 0), 1<<30))
	return s.Queries.RecordListingBids(ctx, db.RecordListingBidsParams{ID: id, HighestCents: &b.HighestCents, Bids: &count, OursCents: &b.OursCents, Now: now})
}

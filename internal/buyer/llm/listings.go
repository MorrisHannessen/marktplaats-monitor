package llm

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/buyer/agent"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/store"
)

// StoreListings is the production agent.Listings (#133): the listing as the
// app knows it (store.ListingNow), without a call to Marktplaats of its own.
// A sold listing reads as unknown until its product no longer finds it.
type StoreListings struct {
	Store *store.Store
	Now   func() time.Time
}

func (l StoreListings) Listing(ctx context.Context, account, itemID string) (agent.Listing, error) {
	now := time.Now()
	if l.Now != nil {
		now = l.Now()
	}
	n, err := l.Store.Queries.OpenNegotiationOf(ctx, db.OpenNegotiationOfParams{UserID: account, ItemID: itemID})
	if errors.Is(err, pgx.ErrNoRows) {
		// Ended meanwhile: the step's claim says so.
		return agent.Listing{}, nil
	}
	if err != nil {
		return agent.Listing{}, err
	}
	v, err := l.Store.ListingNow(ctx, n.ID, now)
	if errors.Is(err, store.ErrNegotiationNotFound) {
		return agent.Listing{}, nil
	}
	if err != nil {
		return agent.Listing{}, err
	}
	return agent.Listing{Status: agent.ListingStatus(v.Status), PriceType: v.PriceType, AskingCents: v.AskingCents,
		HighestBidCents: v.HighestBidCents, Bids: v.Bids, OurBidCents: v.OurBidCents, BidsRead: v.BidsRead}, nil
}

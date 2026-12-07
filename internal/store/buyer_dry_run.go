package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
)

// ErrListingGone is a listing to start on that is no longer stored: its
// alert or listing was pruned, or its product archived.
var ErrListingGone = i18n.E("buyer.listing_gone")

// StartDryRunFromAlert starts a dry run (a proefrit, #79) on the listing of
// an alert of the account's own product, as the alert's Laat de AI bieden
// button asks from chat, for Telegram update update.
func (s *Store) StartDryRunFromAlert(ctx context.Context, account, alert string, chat, update int64, now time.Time) (id string, created bool, err error) {
	if !uuidPattern.MatchString(alert) || !uuidPattern.MatchString(account) {
		return "", false, ErrListingGone
	}
	// The account's own alert before anything of the listing is read.
	row, err := s.Queries.AlertToStart(ctx, db.AlertToStartParams{ID: alert, UserID: account})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, ErrListingGone
	}
	if err != nil {
		return "", false, err
	}
	return s.StartDryRun(ctx, account, row.WatchID, row.ItemID, chat, update, now)
}

// StartDryRun starts a dry run on a listing the account's product watch
// still has, with the product's Koopregels: the agent decides and nothing is
// sent. chat and update are the Telegram chat and update that asked, or 0.
// An open negotiation on the listing is returned instead, with created false.
func (s *Store) StartDryRun(ctx context.Context, account, watch, item string, chat, update int64, now time.Time) (id string, created bool, err error) {
	if !uuidPattern.MatchString(watch) || !uuidPattern.MatchString(account) || !itemIDPattern.MatchString(item) {
		return "", false, ErrListingGone
	}
	view, err := s.Queries.WatchListingView(ctx, db.WatchListingViewParams{WatchID: watch, ItemID: item})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, ErrListingGone
	}
	if err != nil {
		return "", false, err
	}
	listings, err := s.Mongo.FindListingSummaries(ctx, []string{item})
	if err != nil {
		return "", false, err
	}
	l, found := listings[item]
	if !found {
		return "", false, ErrListingGone
	}
	rules, err := s.BuyRules(ctx, watch, account)
	if errors.Is(err, ErrBuyRulesProduct) {
		return "", false, ErrListingGone
	}
	if err != nil {
		return "", false, err
	}
	// The price as this watch saw it, as its alert showed it.
	p := withWatchView(productFrom(l.SeenListing, nil), view.PriceCents, view.PriceType, nil)
	return s.StartNegotiation(ctx, NewNegotiation{Account: account, WatchID: watch, ItemID: item, SellerID: l.SellerID,
		Title: p.Title, URL: p.URL, AskingCents: p.PriceCents, PriceType: p.PriceType, Rules: rules.Rules, DryRun: true,
		Chat: chat, Update: update, FromProduct: true}, now)
}

// OffersDryRun reports whether the alerts of the product st is for get the
// Laat de AI bieden button: its account may use the AI buyer, and its
// Koopregels are on. The press checks both again.
func (s *Store) OffersDryRun(ctx context.Context) (bool, error) {
	if !uuidPattern.MatchString(s.WatchID) {
		return false, nil
	}
	owner, err := s.Queries.WatchBuyerAccount(ctx, s.WatchID)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !owner.Allowed {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	rules, err := s.BuyRules(ctx, s.WatchID, owner.UserID)
	if errors.Is(err, ErrBuyRulesProduct) {
		return false, nil
	}
	return err == nil && rules.Rules.On(), err
}

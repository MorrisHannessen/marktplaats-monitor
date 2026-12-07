package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/buyer/guard"
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
)

// heldFacts is what a yes to a held step is checked against (#132), read
// before the answer's transaction: the listing as the app knows it, and its
// scam verdict. Read false: the question isn't the account's, or is gone;
// the transaction says so.
type heldFacts struct {
	read    bool
	listing ListingView
	scam    guard.Scam
}

// heldFacts reads the listing and the scam verdict of approval's
// negotiation, for account's own question only.
func (s *Store) heldFacts(ctx context.Context, approval, account string, now time.Time) (heldFacts, error) {
	if !uuidPattern.MatchString(approval) || !uuidPattern.MatchString(account) {
		return heldFacts{}, nil
	}
	a, err := s.Queries.ApprovalOf(ctx, approval)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && a.UserID != account {
		return heldFacts{}, nil
	}
	if err != nil {
		return heldFacts{}, err
	}
	listing, err := s.ListingNow(ctx, a.NegotiationID, now)
	if errors.Is(err, ErrNegotiationNotFound) {
		return heldFacts{}, nil
	}
	if err != nil {
		return heldFacts{}, err
	}
	out := heldFacts{read: true, listing: listing}
	if listing.Status == "gone" {
		return out, nil
	}
	row, err := s.Queries.ListingNow(ctx, a.NegotiationID)
	if err != nil {
		return heldFacts{}, err
	}
	ws := s.ForWatch(row.WatchID)
	cfg, _, err := ws.LoadSettings(config.DefaultConfig())
	if err != nil {
		return heldFacts{}, err
	}
	deal, found, err := ws.Deal(ctx, cfg, now, row.ItemID, i18n.NL)
	if err != nil {
		return heldFacts{}, err
	}
	if found && deal.Scam.Level != "" {
		out.scam = guard.Scam{Known: true, Level: deal.Scam.Level, Percent: deal.Scam.Percent}
	}
	return out, nil
}

// recheckHeld says why the step held by question a no longer holds, or "":
// the guard's rules again, with the product's Koopregels as they are now
// (read here, in the answer's transaction) next to the negotiation's copy
// the question was asked under.
func recheckHeld(ctx context.Context, q *db.Queries, n *db.Negotiation, a db.Approval, facts heldFacts) (string, error) {
	var step buyer.Step
	if err := json.Unmarshal(a.Step, &step); err != nil {
		return "", err
	}
	question := buyer.Question{Kind: buyer.QuestionKind(a.Kind), Step: step}
	if len(a.Scam) > 0 {
		var seen buyer.ScamSeen
		if err := json.Unmarshal(a.Scam, &seen); err == nil {
			question.Scam = &seen
		}
	}
	current, err := buyRules(ctx, q, n.WatchID, n.UserID)
	switch {
	case errors.Is(err, ErrBuyRulesProduct):
		// The product was archived or deleted: its rules count as off.
		current = BuyRulesView{}
	case err != nil:
		return "", err
	}
	in := guard.Input{Rules: current.Rules, State: buyer.State(n.State), Now: a.CreatedAt}
	if facts.read {
		in.Scam = facts.scam
		in.Listing = guard.Listing{BidListing: buyer.BidPriceType(facts.listing.PriceType), AskingCents: facts.listing.AskingCents, Status: facts.listing.Status}
	} else {
		in.Listing.BidListing = buyer.BidPriceType(n.PriceType)
	}
	refusals := guard.Recheck(in, readRules(n.ID, n.Rules), buyer.BidPriceType(n.PriceType), question)
	if len(refusals) == 0 {
		return "", nil
	}
	reasons := make([]string, 0, len(refusals))
	for _, r := range refusals {
		reasons = append(reasons, r.Reason)
	}
	why := "ja geldt niet meer: " + strings.Join(reasons, "; ")
	for utf8.RuneCountInString(why) > buyer.MaxNote {
		_, size := utf8.DecodeLastRuneInString(why)
		why = why[:len(why)-size]
	}
	return why, nil
}

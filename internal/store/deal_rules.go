package store

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/deals"
	"marktplaats-monitor/internal/i18n"
)

// The deal rules (config.DealRules) an admin sets on the Dealregels page: the
// newest row of deal_rules, or the defaults before the first save.

var (
	ErrDealRulesConflict = i18n.E("rules.conflict")
	ErrDealRulesProduct  = i18n.E("rules.no_product")
)

// dealRulesHistory is how many saves the page lists.
const dealRulesHistory = 10

// currentDealRules returns the rules that hold and the ID of their save, ""
// for the defaults. Rules stored by a newer build with a field this one
// doesn't know still load: only what this build knows is read.
func currentDealRules(ctx context.Context, q *db.Queries) (config.DealRules, string, error) {
	row, err := q.CurrentDealRules(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return config.DefaultDealRules(), "", nil
	}
	if err != nil {
		return config.DefaultDealRules(), "", err
	}
	rules, ok := storedDealRules(row.Rules)
	if !ok {
		// Saved by a newer build with something this one doesn't accept (a
		// rollback): the defaults, said loudly, rather than a half reading.
		slog.Warn("stored deal rules can't be used by this build; using the defaults", "rules_id", row.ID)
	}
	return rules, row.ID, nil
}

// storedDealRules reads stored rules over the defaults. Stored rules were
// valid when saved; rules that no longer are fall back to the defaults, and
// ok is false.
func storedDealRules(b []byte) (config.DealRules, bool) {
	r := config.DefaultDealRules()
	if json.Unmarshal(b, &r) != nil {
		return config.DefaultDealRules(), false
	}
	r.Normalize()
	if r.Validate() != nil {
		return config.DefaultDealRules(), false
	}
	return r, true
}

// DealRules returns the rules that hold.
func (s *Store) DealRules(ctx context.Context) (config.DealRules, error) {
	r, _, err := currentDealRules(ctx, s.Queries)
	return r, err
}

// withDealRules puts the rules that hold in cfg.
func withDealRules(ctx context.Context, q *db.Queries, cfg config.Config) (config.Config, error) {
	r, _, err := currentDealRules(ctx, q)
	cfg.Rules = r
	return cfg, err
}

// DealRulesSave is one save, for the page's history.
type DealRulesSave struct {
	ID      string           `json:"id"`
	SavedMS int64            `json:"saved_ms"`
	Email   string           `json:"email"`
	Rules   config.DealRules `json:"rules"`
}

// DealRulesProduct is a product the rules can be tried on.
type DealRulesProduct struct {
	ID       string `json:"id"`
	Query    string `json:"query"`
	Email    string `json:"email"`
	Enabled  bool   `json:"enabled"`
	Listings int    `json:"listings"`
}

// DealRulesView is the Dealregels page: the rules that hold, the defaults,
// the last saves, the accessory kinds and the products to try them on.
type DealRulesView struct {
	Rules       config.DealRules   `json:"rules"`
	Version     string             `json:"version"`
	Defaults    config.DealRules   `json:"defaults"`
	History     []DealRulesSave    `json:"history"`
	Accessories []string           `json:"accessories"`
	Products    []DealRulesProduct `json:"products"`
}

// DealRulesPage returns the Dealregels page.
func (s *Store) DealRulesPage(ctx context.Context, now time.Time) (DealRulesView, error) {
	out := DealRulesView{Defaults: config.DefaultDealRules(), History: []DealRulesSave{}, Accessories: []string{}, Products: []DealRulesProduct{}}
	var err error
	if out.Rules, out.Version, err = currentDealRules(ctx, s.Queries); err != nil {
		return out, err
	}
	saves, err := s.Queries.DealRulesHistory(ctx, dealRulesHistory)
	if err != nil {
		return out, err
	}
	for _, save := range saves {
		rules, _ := storedDealRules(save.Rules)
		out.History = append(out.History, DealRulesSave{ID: save.ID, SavedMS: save.SavedAt.UnixMilli(), Email: save.Email, Rules: rules})
	}
	for _, kind := range deals.AccessoryKinds {
		out.Accessories = append(out.Accessories, kind.Key)
	}
	products, err := s.Queries.DealRulesProducts(ctx, now.Add(-deals.ComparisonWindow))
	if err != nil {
		return out, err
	}
	for _, p := range products {
		out.Products = append(out.Products, DealRulesProduct{ID: p.ID, Query: p.Query, Email: p.Email, Enabled: p.Enabled, Listings: int(p.Listings)})
	}
	return out, nil
}

// SaveDealRules saves rules as admin's, when the rules that hold are still
// version (the ID the page loaded, "" for the defaults): two admins can't
// overwrite each other unseen. The products follow them from their next check.
func (s *Store) SaveDealRules(ctx context.Context, admin string, rules config.DealRules, version string) error {
	rules.Normalize()
	if err := rules.Validate(); err != nil {
		return err
	}
	b, err := json.Marshal(rules)
	if err != nil {
		return err
	}
	return s.InTx(ctx, func(q *db.Queries) error {
		if err := q.LockDealRules(ctx); err != nil {
			return err
		}
		_, current, err := currentDealRules(ctx, q)
		if err != nil {
			return err
		}
		if current != version {
			return ErrDealRulesConflict
		}
		_, err = q.InsertDealRules(ctx, db.InsertDealRulesParams{Rules: b, SavedBy: UserParam(admin)})
		return err
	})
}

// DealRulesTrial is a trial of new rules against the ones that hold: on one
// product in full, and per product the deals a day.
type DealRulesTrial struct {
	Product  string             `json:"product"`
	Before   deals.Trial        `json:"before"`
	After    deals.Trial        `json:"after"`
	Changes  deals.TrialChanges `json:"changes"`
	Products []DealRulesEffect  `json:"products"`
}

// DealRulesEffect is what new rules change for one product.
type DealRulesEffect struct {
	ID     string  `json:"id"`
	Query  string  `json:"query"`
	Before float64 `json:"before"`
	After  float64 `json:"after"`
}

// dealRulesTrialProducts is how many products a trial sums up: the ones that
// saw the most listings.
const dealRulesTrialProducts = 12

// dealRulesTrials lets one trial run at a time: a trial reads and assesses a
// lot, and two admins or tabs would otherwise run theirs side by side.
var dealRulesTrials = make(chan struct{}, 1)

// TryDealRules tries rules on the product with ID product (the one that saw
// the most listings for ""), against the rules that hold, and sums up the
// others. It reads only what is stored.
func (s *Store) TryDealRules(ctx context.Context, product string, rules config.DealRules, now time.Time) (DealRulesTrial, error) {
	out := DealRulesTrial{Products: []DealRulesEffect{}}
	rules.Normalize()
	if err := rules.Validate(); err != nil {
		return out, err
	}
	select {
	case dealRulesTrials <- struct{}{}:
		defer func() { <-dealRulesTrials }()
	case <-ctx.Done():
		return out, ctx.Err()
	}
	current, _, err := currentDealRules(ctx, s.Queries)
	if err != nil {
		return out, err
	}
	products, err := s.Queries.DealRulesProducts(ctx, now.Add(-deals.ComparisonWindow))
	if err != nil {
		return out, err
	}
	if product == "" && len(products) > 0 {
		product = products[0].ID
	}
	found := false
	for i, p := range products {
		if p.ID == product {
			found = true
		} else if i >= dealRulesTrialProducts || p.Listings == 0 {
			continue
		}
		if err := ctx.Err(); err != nil {
			return out, err
		}
		before, after, err := s.tryOn(ctx, p.ID, current, rules, now)
		if err != nil {
			return out, err
		}
		if p.ID == product {
			out.Product, out.Before, out.After, out.Changes = p.ID, before, after, deals.Changes(before, after)
		}
		if p.Listings > 0 {
			out.Products = append(out.Products, DealRulesEffect{ID: p.ID, Query: p.Query, Before: before.PerDay, After: after.PerDay})
		}
	}
	if product != "" && !found {
		return out, ErrDealRulesProduct
	}
	return out, nil
}

// tryOn runs the rules that hold and the new ones over one product's
// listings of the last days.
func (s *Store) tryOn(ctx context.Context, id string, current, rules config.DealRules, now time.Time) (deals.Trial, deals.Trial, error) {
	watch := s.ForWatch(id)
	w, found, err := watch.loadWatch(ctx)
	if err != nil || !found {
		return deals.Trial{}, deals.Trial{}, err
	}
	cfg, err := configFromWatch(w)
	if err != nil {
		return deals.Trial{}, deals.Trial{}, err
	}
	list, _, err := watch.LoadDeals(ctx, s.Queries, cfg, now)
	if err != nil {
		return deals.Trial{}, deals.Trial{}, err
	}
	return deals.TryRules(list, cfg, current, now), deals.TryRules(list, cfg, rules, now), nil
}

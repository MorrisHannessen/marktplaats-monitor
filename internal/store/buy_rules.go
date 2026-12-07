package store

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
)

// The Koopregels (#76): per product in watches.buy_rules, per account in
// buyer_accounts. Nothing here enforces them (#78, #83). Paying without a yes
// needs a spend cap on the account; both saves hold the account's lock, so a
// product and its account can't each save half of that rule at once.

var (
	ErrBuyRulesConflict = i18n.E("buy.conflict")
	ErrBuyRulesProduct  = i18n.E("watch.not_found")
	ErrBuyPayNeedsCap   = i18n.E("buy.pay_needs_cap")
	// ErrBuyNotAdmin: the account is no longer an admin, or was deleted or
	// blocked, since the request passed the route's check.
	ErrBuyNotAdmin = i18n.E("web.admin_only")
)

// lockBuyer starts a Koopregels save of owner's: it share-locks owner's row
// and fails unless owner is still an admin (a demotion then waits for the
// save, or the save sees it), and takes the account's lock, which both saves
// hold so the spend-cap rule holds between a product and its account.
func lockBuyer(ctx context.Context, q *db.Queries, owner string) error {
	admin, err := q.LockBuyerAdmin(ctx, owner)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !admin {
		return ErrBuyNotAdmin
	}
	if err != nil {
		return err
	}
	return q.LockBuyRules(ctx, owner)
}

// BuyRulesView is a product's Koopregels with their revision, and the defaults.
type BuyRulesView struct {
	Rules    config.BuyRules `json:"rules"`
	Revision int64           `json:"revision"`
	Defaults config.BuyRules `json:"defaults"`
}

// BuyerAccountView is an account's Koopregels with their revision (0 before
// the first save), and the defaults.
type BuyerAccountView struct {
	Settings config.BuyerAccount `json:"settings"`
	Revision int64               `json:"revision"`
	Defaults config.BuyerAccount `json:"defaults"`
}

// storedBuyRules reads a product's stored rules; rules this build can't read
// are off.
func storedBuyRules(watch string, b []byte) config.BuyRules {
	r, err := config.ReadBuyRules(b)
	if err != nil {
		slog.Warn("buy rules read as off", "watch_id", watch, "error", err)
	}
	return r
}

// storedBuyerAccount reads an account's stored rules; rules this build can't
// read are the defaults, without a spend cap. Own details it can't read are
// left out, and the rest stays (#151).
func storedBuyerAccount(user string, b, own []byte) config.BuyerAccount {
	a, err := config.ReadBuyerAccount(b)
	if err != nil {
		slog.Warn("buyer account read as the defaults", "user_id", user, "error", err)
		return a
	}
	var o config.OwnDetails
	if len(own) > 0 {
		if err := json.Unmarshal(own, &o); err != nil {
			slog.Warn("buyer account's own details left out", "user_id", user, "error", err)
			return a
		}
	}
	with, err := a.WithOwn(o)
	if err != nil {
		slog.Warn("buyer account's own details left out", "user_id", user, "error", err)
	}
	return with
}

// BuyRules returns the Koopregels of owner's product watch, which must not be
// archived.
func (s *Store) BuyRules(ctx context.Context, watch, owner string) (BuyRulesView, error) {
	return buyRules(ctx, s.Queries, watch, owner)
}

func buyRules(ctx context.Context, q *db.Queries, watch, owner string) (BuyRulesView, error) {
	row, err := q.WatchBuyRules(ctx, db.WatchBuyRulesParams{ID: watch, Owner: owner})
	if errors.Is(err, pgx.ErrNoRows) {
		return BuyRulesView{}, ErrBuyRulesProduct
	}
	if err != nil {
		return BuyRulesView{}, err
	}
	return BuyRulesView{Rules: storedBuyRules(watch, row.BuyRules), Revision: row.BuyRulesRevision, Defaults: config.DefaultBuyRules()}, nil
}

// buyerAccount returns user's rules and their revision: the defaults and 0
// before the first save.
func buyerAccount(ctx context.Context, q *db.Queries, user string) (config.BuyerAccount, int64, error) {
	row, err := q.BuyerAccount(ctx, user)
	if errors.Is(err, pgx.ErrNoRows) {
		return config.DefaultBuyerAccount(), 0, nil
	}
	if err != nil {
		return config.DefaultBuyerAccount(), 0, err
	}
	return storedBuyerAccount(user, row.Settings, row.Own), row.Revision, nil
}

// spendCaps returns user's spend caps for a spending decision (#83). Rules
// this build can't read fail closed: caps of 0, so no AI bid fits and each
// becomes a question for the user.
func spendCaps(ctx context.Context, q *db.Queries, user string) (config.BuyerAccount, error) {
	row, err := q.BuyerAccount(ctx, user)
	if errors.Is(err, pgx.ErrNoRows) {
		return config.DefaultBuyerAccount(), nil
	}
	if err != nil {
		return config.BuyerAccount{}, err
	}
	a, err := config.ReadBuyerAccount(row.Settings)
	if err != nil {
		slog.Warn("buyer account unreadable: spend caps of 0", "user_id", user, "error", err)
		none := int64(0)
		a.SpendCapDayCents, a.SpendCapWeekCents = &none, &none
	}
	return a, nil
}

// SaveBuyRules saves the Koopregels of owner's product watch, when they are
// still at revision. Paying without a yes needs a spend cap on the account.
func (s *Store) SaveBuyRules(ctx context.Context, watch, owner string, rules config.BuyRules, revision int64) (BuyRulesView, error) {
	if err := rules.Validate(); err != nil {
		return BuyRulesView{}, err
	}
	b, err := json.Marshal(rules)
	if err != nil {
		return BuyRulesView{}, err
	}
	var view BuyRulesView
	err = s.InTx(ctx, func(q *db.Queries) error {
		if err := lockBuyer(ctx, q, owner); err != nil {
			return err
		}
		// Another account's product, or one that's gone, is a 404 first,
		// then a save that came in between a 409.
		current, err := buyRules(ctx, q, watch, owner)
		if err != nil {
			return err
		}
		if current.Revision != revision {
			return ErrBuyRulesConflict
		}
		if rules.PayWithoutYes {
			account, _, err := buyerAccount(ctx, q, owner)
			if err != nil {
				return err
			}
			if !account.HasSpendCap() {
				return ErrBuyPayNeedsCap
			}
		}
		n, err := q.SaveWatchBuyRules(ctx, db.SaveWatchBuyRulesParams{BuyRules: b, ID: watch, Owner: owner, Revision: revision})
		if err != nil {
			return err
		}
		view, err = buyRules(ctx, q, watch, owner)
		if err == nil && n == 0 {
			// The product is there, so another save came first.
			return ErrBuyRulesConflict
		}
		if err != nil {
			return err
		}
		// The max or the mode changed: the account is told in Telegram, in
		// this transaction (#93 Q5, #83).
		return rulesNotice(ctx, q, owner, watch, current.Rules, view.Rules, time.Now())
	})
	return view, err
}

// BuyerAccount returns user's Koopregels.
func (s *Store) BuyerAccount(ctx context.Context, user string) (BuyerAccountView, error) {
	a, revision, err := buyerAccount(ctx, s.Queries, user)
	return BuyerAccountView{Settings: a, Revision: revision, Defaults: config.DefaultBuyerAccount()}, err
}

// SaveBuyerAccount saves user's Koopregels, when they are still at revision
// (0 before the first save). Clearing the spend cap is refused while a
// product pays without a yes; the error names those products.
func (s *Store) SaveBuyerAccount(ctx context.Context, user string, settings config.BuyerAccount, revision int64) (BuyerAccountView, error) {
	if err := settings.Validate(); err != nil {
		return BuyerAccountView{}, err
	}
	stored, details := settings.Split()
	b, err := json.Marshal(stored)
	if err != nil {
		return BuyerAccountView{}, err
	}
	own, err := json.Marshal(details)
	if err != nil {
		return BuyerAccountView{}, err
	}
	var view BuyerAccountView
	err = s.InTx(ctx, func(q *db.Queries) error {
		if err := lockBuyer(ctx, q, user); err != nil {
			return err
		}
		// A save that came in between is a 409 before anything else.
		before, current, err := buyerAccount(ctx, q, user)
		if err != nil {
			return err
		} else if current != revision {
			return ErrBuyRulesConflict
		}
		if !settings.HasSpendCap() {
			paying, err := q.ProductsPayingWithoutYes(ctx, UserParam(user))
			if err != nil {
				return err
			}
			if len(paying) > 0 {
				names := make([]string, len(paying))
				for i, p := range paying {
					names[i] = p.Query
				}
				return i18n.E("buy.cap_in_use", strings.Join(names, ", "))
			}
		}
		var n int64
		if revision == 0 {
			n, err = q.InsertBuyerAccount(ctx, db.InsertBuyerAccountParams{UserID: user, Settings: b, Own: own})
		} else {
			n, err = q.UpdateBuyerAccount(ctx, db.UpdateBuyerAccountParams{UserID: user, Settings: b, Own: own, Revision: revision})
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrBuyRulesConflict
		}
		saved, current, err := buyerAccount(ctx, q, user)
		view = BuyerAccountView{Settings: saved, Revision: current, Defaults: config.DefaultBuyerAccount()}
		if err != nil {
			return err
		}
		// The spend caps changed: the account is told in Telegram (#83).
		return capsNotice(ctx, q, user, before, saved, time.Now())
	})
	return view, err
}

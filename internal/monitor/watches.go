package monitor

import (
	"context"
	"errors"
	"regexp"
	"sort"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/store"
)

var ErrWatchNotFound = i18n.E("watch.not_found")

// maxWatches is the most watches, of all accounts together, that are not
// archived.
const maxWatches = 50

type WatchView struct {
	SettingsView
	Status RuntimeView `json:"status"`
}
type DashboardView struct {
	Watches  []WatchView        `json:"watches"`
	Telegram store.TelegramInfo `json:"telegram"`
	Defaults config.Config      `json:"defaults"`
	Shared   store.SharedStatus `json:"shared"`
	// Limit is how many products the account may follow at a time; null for
	// an admin.
	Limit *int `json:"limit"`
}

// Replace is the product a swap stops (#15): one of the account's own that
// isn't archived, at Revision. The swap archives it and creates or restores
// the other in one transaction, so a normal account at its limit can change
// products, and nothing changes when either step fails.
type Replace struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
}

// Fleet is every watch.
type Fleet struct {
	// Primary is used for what all watches share: Telegram, the scrapers' status
	// and the lock on the limits. It is no watch of its own.
	Primary *Manager
}

func NewFleet(primary *Manager) *Fleet { return &Fleet{Primary: primary} }

// UUIDPattern matches an ID as Postgres prints it. Postgres also accepts
// other spellings of a UUID; those are not a watch's ID.
var UUIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func (f *Fleet) manager(id string) *Manager {
	m := *f.Primary
	m.Store = f.Primary.Store.ForWatch(id)
	return &m
}

func (f *Fleet) watchOwner(id string) (user string, archived, found bool, err error) {
	if !UUIDPattern.MatchString(id) {
		return "", false, false, nil
	}
	return f.Primary.Store.WatchOwner(context.Background(), id)
}

// Lookup returns a watch that is not archived.
func (f *Fleet) Lookup(id string) (*Manager, error) {
	_, archived, found, err := f.watchOwner(id)
	if err != nil {
		return nil, err
	}
	if !found || archived {
		return nil, ErrWatchNotFound
	}
	return f.manager(id), nil
}

// OwnerOf returns the account of a watch, archived or not. An ID that is not a
// known watch belongs to nobody: "" is no account's ID.
func (f *Fleet) OwnerOf(id string) string {
	user, _, found, err := f.watchOwner(id)
	if err != nil || !found {
		return ""
	}
	return user
}

// Owned looks up a watch for an account; other accounts' watches look missing.
func (f *Fleet) Owned(id string, user string) (*Manager, error) {
	owner, archived, found, err := f.watchOwner(id)
	if err != nil {
		return nil, err
	}
	if !found || archived || owner != user {
		return nil, ErrWatchNotFound
	}
	return f.manager(id), nil
}

// DashboardFor lists one account's watches, and whether it has a chat for their
// alerts. Only admins see the shared Telegram bot.
func (f *Fleet) DashboardFor(account store.Account) (DashboardView, error) {
	ctx := context.Background()
	out := DashboardView{Watches: []WatchView{}, Defaults: config.DefaultConfig(), Limit: WatchLimit(account)}
	out.Defaults.Search.Query = ""
	var err error
	out.Telegram, err = f.Primary.Store.TelegramInfoFor(ctx, account)
	if err != nil {
		return out, err
	}
	out.Shared, err = f.Primary.Store.SharedStatus()
	if err != nil {
		return out, err
	}
	watches, err := f.Primary.Store.UserWatches(ctx, account.ID)
	if err != nil {
		return out, err
	}
	for _, w := range watches {
		view := SettingsView{w.ID, w.Config, w.Revision, store.TelegramInfo{Ready: out.Telegram.Ready}}
		st, err := f.manager(w.ID).runtime(view, out.Shared)
		if err != nil {
			return out, err
		}
		out.Watches = append(out.Watches, WatchView{view, st})
	}
	sort.SliceStable(out.Watches, func(i, j int) bool {
		a, b := out.Watches[i], out.Watches[j]
		if a.Config.Monitor.Enabled != b.Config.Monitor.Enabled {
			return a.Config.Monitor.Enabled
		}
		return a.Config.Search.Query < b.Config.Search.Query
	})
	return out, nil
}

// CreateFor makes a new watch for the account, paused. With replace it stops
// that one in the same step (a swap).
func (f *Fleet) CreateFor(cfg config.Config, account store.Account, replace *Replace) (SettingsView, error) {
	if err := cfg.Validate(); err != nil {
		return SettingsView{}, err
	}
	if err := AccountRules(cfg, account); err != nil {
		return SettingsView{}, err
	}
	// Creation starts paused. Saving a draft never initiates network traffic.
	if cfg.Monitor.Enabled {
		return SettingsView{}, i18n.E("watch.start_paused")
	}
	ctx := context.Background()
	var id string
	// The checks and the new watch in one locked step, so two requests at once
	// cannot both pass the limits, and alerts don't go on during an unlink.
	err := f.Primary.Store.WithWatchesLocked(ctx, func(q *db.Queries) error {
		if err := f.replace(ctx, q, account, replace); err != nil {
			return err
		}
		if err := belowLimits(ctx, q, account); err != nil {
			return err
		}
		if cfg.Notifications.Enabled {
			ready, err := q.UserHasAlertChat(ctx, account.ID)
			if err != nil {
				return err
			}
			if !ready {
				return store.ErrNoTelegramChat
			}
		}
		var err error
		id, err = f.Primary.Store.CreateWatch(ctx, q, cfg, account.ID)
		return err
	})
	if err != nil {
		return SettingsView{}, err
	}
	return f.manager(id).View()
}

// replace archives the watch a swap stops, in the transaction of q, before
// the limits are counted. Another account's watch looks missing; an archived
// one or another revision is a conflict.
func (f *Fleet) replace(ctx context.Context, q *db.Queries, account store.Account, r *Replace) error {
	if r == nil {
		return nil
	}
	owner, archived, found, err := f.watchOwner(r.ID)
	if err != nil {
		return err
	}
	if !found || owner != account.ID {
		return ErrWatchNotFound
	}
	if archived {
		return store.ErrConflict
	}
	return f.manager(r.ID).Store.ArchiveWatchWith(ctx, q, r.Revision)
}

// belowLimits reports whether the account may have one more watch that is not
// archived. Call it with the watches locked, in the transaction of the change.
func belowLimits(ctx context.Context, q *db.Queries, account store.Account) error {
	n, err := q.CountActiveWatches(ctx)
	if err != nil {
		return err
	}
	if n >= maxWatches {
		return i18n.E("watch.total_limit", maxWatches)
	}
	if account.Admin() {
		return nil
	}
	n, err = q.CountUserWatches(ctx, store.UserParam(account.ID))
	if err != nil {
		return err
	}
	if n >= accountWatchLimit {
		return ErrWatchLimit
	}
	return nil
}

// Archive archives a watch at revision. Its scraper, if one is checking it,
// throws the results away.
func (f *Fleet) Archive(id string, revision int64) error {
	m, err := f.Lookup(id)
	if err != nil {
		return err
	}
	return m.Store.ArchiveWatch(context.Background(), revision)
}

// Restore brings back an archived watch of the account. It counts against the
// limits like a new one, or archiving and restoring would get around them.
// With replace it stops that one in the same step: undoing a swap.
func (f *Fleet) Restore(id string, revision int64, account store.Account, replace *Replace) (SettingsView, error) {
	ctx := context.Background()
	owner, _, found, err := f.watchOwner(id)
	if err != nil || !found || owner != account.ID {
		return SettingsView{}, errors.Join(err, ErrWatchNotFound)
	}
	m := f.manager(id)
	err = m.Store.WithWatchesLocked(ctx, func(q *db.Queries) error {
		if err := f.replace(ctx, q, account, replace); err != nil {
			return err
		}
		if err := belowLimits(ctx, q, account); err != nil {
			return err
		}
		return m.Store.RestoreWatchWith(ctx, q, revision)
	})
	if err != nil {
		return SettingsView{}, err
	}
	return m.View()
}

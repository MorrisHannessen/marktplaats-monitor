package monitor

import (
	"context"
	"errors"
	"time"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/store"
)

// RestoreAccount brings back a deleted account whose owner signed in with the
// right password and chose to restore it (#17). The products the delete
// archived come back stopped, as far as the limits allow; the rest stay
// archived, and the account comes back anyway. It returns how many came back
// and how many the limits kept archived.
func (f *Fleet) RestoreAccount(ctx context.Context, user, site string, now time.Time) (back, held int, err error) {
	err = f.Primary.Store.WithWatchesLocked(ctx, func(q *db.Queries) error {
		back, held = 0, 0
		deleted, err := store.LockDeletedAccount(ctx, q, user, now)
		if err != nil {
			return err
		}
		watches, err := q.WatchesArchivedAt(ctx, db.WatchesArchivedAtParams{UserID: &user, ArchivedAt: &deleted.DeletedAt})
		if err != nil {
			return err
		}
		for _, watch := range watches {
			if err := belowLimits(ctx, q, deleted.Account); err != nil {
				if _, limit := errors.AsType[*i18n.Error](err); !limit {
					return err
				}
				held++
				continue
			}
			n, err := q.RestoreArchivedWatch(ctx, watch)
			if err != nil {
				return err
			}
			back += int(n)
		}
		return f.Primary.Store.FinishRestore(ctx, q, deleted.Account, site, now)
	})
	if err != nil {
		return 0, 0, err
	}
	return back, held, nil
}

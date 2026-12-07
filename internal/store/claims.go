package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.mongodb.org/mongo-driver/v2/bson"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/products"
)

// ErrNotDue means there is no work for this scraper now: nothing is due, its
// next request slot has not come yet, it is stopped, or it stands by (the
// scrapers before it keep every watch on time, see onDuty). A blocked
// account's watches are never due.
var ErrNotDue = errors.New("nothing to check now: no watch is due, this scraper waits for its next request slot, is stopped or stands by, another scraper is checking the watch, or its account is blocked")

// WatchLease is how long a scraper holds a watch it checks. A scraper that
// crashes loses the watch after this, and another one takes it over.
const WatchLease = 15 * time.Minute

// Price checks wait for a scraper for at most PriceCheckClaimWindow (two
// request slots: when price checks queue up, every other slot goes to a
// watch); the browser waits for at most PriceCheckTimeout for a check no
// scraper started, and PriceCheckRunTimeout for one that runs. Then the web
// app fails them.
const (
	PriceCheckClaimWindow = 150 * time.Second
	PriceCheckTimeout     = 3 * time.Minute
	PriceCheckRunTimeout  = 2 * time.Minute
)

// ClaimedWatch is a watch a scraper claimed for one check. LockedUntil is
// also the claim's token: only the claim that set it can save the check's
// results or let the watch go.
type ClaimedWatch struct {
	ID          string
	Revision    int64
	Config      config.Config
	LockedUntil time.Time
	// Requested is true for a "check now".
	Requested bool
}

// ClaimOptions steer which watch ClaimWatch takes.
type ClaimOptions struct {
	// Only claims this watch alone, when it is due (the once command).
	Only string
	// YieldToPriceChecks leaves the slot to a price check that is waiting.
	YieldToPriceChecks bool
	// PreferRequested takes a "check now" before the watch due longest.
	PreferRequested bool
}

// ClaimWatch takes this scraper's next request slot and the watch it should
// check now, both or neither. It returns ErrNotDue when there is nothing to
// do. A watch whose settings cannot be read is still claimed, so it does not
// block the others: the error comes with its ID. now is this scraper's time,
// for its request slot and the price checks; the line of watches and the
// lease run on the database's clock (#121).
func (s *Store) ClaimWatch(ctx context.Context, now time.Time, o ClaimOptions) (ClaimedWatch, error) {
	var out ClaimedWatch
	var badSettings error
	err := s.InTx(ctx, func(q *db.Queries) error {
		if o.Only == "" && o.YieldToPriceChecks {
			waiting, err := q.PendingSearchJobs(ctx, now.Add(-PriceCheckClaimWindow))
			if err != nil {
				return err
			}
			if waiting {
				return ErrNotDue
			}
		}
		// The once command checks its watch whichever scraper it runs as. A
		// scraper that stands by leaves its request slot alone.
		if o.Only == "" {
			if working, err := s.onDuty(ctx, q); err != nil {
				return err
			} else if !working {
				return ErrNotDue
			}
		}
		if err := s.takeRequestSlot(ctx, q, now); err != nil {
			return err
		}
		var onlyWatch *string
		if o.Only != "" {
			onlyWatch = &o.Only
		}
		// Pick and claim read the line at one time under a test clock.
		clock := s.lineClock()
		picked, err := q.PickWatch(ctx, db.PickWatchParams{Clock: clock, OnlyWatch: onlyWatch, PreferRequested: o.PreferRequested})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotDue
		}
		if err != nil {
			return err
		}
		w, err := q.ClaimWatch(ctx, db.ClaimWatchParams{Clock: clock, ID: picked.ID, ScraperID: s.ScraperID, LeaseSeconds: WatchLease.Seconds()})
		if err != nil {
			return err
		}
		out = ClaimedWatch{ID: w.ID, Revision: w.Revision, LockedUntil: *w.LockedUntil, Requested: picked.Requested}
		if out.Config, err = configFromWatch(w); err == nil {
			err = out.Config.Validate()
		}
		if err == nil {
			if out.Config, err = withDealRules(ctx, q, out.Config); err != nil {
				return err
			}
		}
		if err != nil {
			badSettings = fmt.Errorf("the settings of watch %s cannot be used: %w", w.ID, err)
		}
		return nil
	})
	if err != nil {
		return ClaimedWatch{}, err // nothing was claimed
	}
	return out, badSettings
}

// WatchDue reports whether a scraper has a watch to check now.
func (s *Store) WatchDue(ctx context.Context) (bool, error) {
	return s.Queries.WatchDue(ctx, s.lineClock())
}

// lineClock is the time the line of watches is read at: nil for the
// database's clock_timestamp(), unless a test set Clock.
func (s *Store) lineClock() *time.Time {
	if s.Clock == nil {
		return nil
	}
	t := s.Clock()
	return &t
}

// Heartbeat tells the dashboard this scraper is running.
func (s *Store) Heartbeat(ctx context.Context) error {
	return s.Queries.ScraperHeartbeat(ctx, s.ScraperID)
}

// SetEgress records the address this scraper searches from: its proxy
// (marktplaats.ProxyLabel, without the password) or "direct". Scrapers with
// the same address share their refusals and waits (Failure).
func (s *Store) SetEgress(ctx context.Context, egress string) error {
	return s.Queries.SetScraperEgress(ctx, db.SetScraperEgressParams{ID: s.ScraperID, Egress: egress})
}

// ScraperAlive is how recent a scraper's heartbeat must be for it to count
// (in SharedScraperStatus).
const ScraperAlive = 2 * time.Minute

func (s *Store) takeRequestSlot(ctx context.Context, q *db.Queries, now time.Time) error {
	n, err := q.TakeRequestSlot(ctx, db.TakeRequestSlotParams{ID: s.ScraperID, NextRequestAt: now.Add(SharedRequestGap), Now: now})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotDue
	}
	return nil
}

// FinishWatch lets go of a watch this scraper claimed, unless another claim
// took it over meanwhile.
func (s *Store) FinishWatch(ctx context.Context, claim ClaimedWatch) error {
	return s.Queries.FinishWatch(ctx, db.FinishWatchParams{ID: claim.ID, ScraperID: s.ScraperID, LockedUntil: claim.LockedUntil})
}

// PriceCheckSucceeded resets this scraper's count of failed searches, as a
// watch's successful search does.
func (s *Store) PriceCheckSucceeded(ctx context.Context) error {
	return s.Queries.ScraperSucceeded(ctx, s.ScraperID)
}

// SetWatchError shows why the last check of this watch failed.
func (s *Store) SetWatchError(ctx context.Context, message string) error {
	return s.Queries.SetWatchError(ctx, db.SetWatchErrorParams{ID: s.WatchID, LastError: message})
}

// ScraperFailures is how many searches of this scraper failed in a row.
func (s *Store) ScraperFailures(ctx context.Context) (int, error) {
	row, err := s.Queries.GetScraper(ctx, s.ScraperID)
	return int(row.Failures), err
}

// ErrCheckQueued means a check of the watch is already waiting or running.
var ErrCheckQueued = i18n.E("watch.check_queued")

// RequestCheck asks the scrapers to check this watch first, also when it is
// paused.
func (s *Store) RequestCheck(ctx context.Context) error {
	n, err := s.Queries.RequestCheck(ctx, s.WatchID)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrCheckQueued
	}
	return nil
}

// PriceCheckJob is a price check a scraper claimed.
type PriceCheckJob struct {
	ID    string
	Query string
	// Bids: read the bids of the bid listings after the price.
	Bids bool
}

// ClaimPriceCheck takes this scraper's next request slot and the oldest price
// check that is waiting, both or neither, or returns ErrNotDue.
func (s *Store) ClaimPriceCheck(ctx context.Context, now time.Time) (PriceCheckJob, error) {
	var out PriceCheckJob
	err := s.InTx(ctx, func(q *db.Queries) error {
		waiting, err := q.PendingSearchJobs(ctx, now.Add(-PriceCheckClaimWindow))
		if err != nil {
			return err
		}
		if !waiting {
			return ErrNotDue
		}
		if working, err := s.onDuty(ctx, q); err != nil {
			return err
		} else if !working {
			return ErrNotDue
		}
		if err := s.takeRequestSlot(ctx, q, now); err != nil {
			return err
		}
		job, err := q.ClaimSearchJob(ctx, db.ClaimSearchJobParams{ScraperID: &s.ScraperID, Now: &now, Since: now.Add(-PriceCheckClaimWindow)})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotDue // another scraper took it first
		}
		out = PriceCheckJob{ID: job.ID, Query: job.Query, Bids: job.Bids}
		return err
	})
	return out, err
}

// FinishPriceCheck stores a price check's result, or why it failed.
func (s *Store) FinishPriceCheck(ctx context.Context, id string, result any, failure string, now time.Time) error {
	params := db.FinishSearchJobParams{ID: id, Status: "failed", Error: failure, Now: &now}
	if failure == "" {
		b, err := json.Marshal(result)
		if err != nil {
			return err
		}
		params.Status, params.Result = "done", b
	}
	return s.Queries.FinishSearchJob(ctx, params)
}

// StorePriceCheckSearch keeps what a price check's search returned: the
// listings and sellers, and the search itself with the job's ID.
func (s *Store) StorePriceCheckSearch(ctx context.Context, jobID string, search marktplaats.SearchConfig, result marktplaats.SearchResult, fetchedAt time.Time) error {
	if err := s.storeProducts(ctx, result.Products, fetchedAt); err != nil {
		return err
	}
	ids := make([]string, 0, len(result.Products))
	for _, p := range result.Products {
		ids = append(ids, p.ID)
	}
	_, err := s.Mongo.InsertSearch(ctx, products.Search{
		ID: bson.NewObjectID(), JobID: jobID, ScraperID: s.ScraperID, Params: search.Values(),
		FetchedAt: fetchedAt, Total: result.Total, ItemIDs: ids,
	})
	return err
}

// ErrPriceCheckBusy means the account already has a price check waiting.
var ErrPriceCheckBusy = i18n.E("web.price_check_busy")

// PriceChecksPerHour is how many price checks one account may start in an
// hour, so a few accounts cannot keep the scrapers from the watches.
const PriceChecksPerHour = 20

// ErrPriceCheckLimit means the account started PriceChecksPerHour already.
var ErrPriceCheckLimit = i18n.E("web.price_check_limit")

// StartPriceCheck adds a price check for user and returns its ID. Old checks
// are removed, and ones nobody finished in time are failed, first.
func (s *Store) StartPriceCheck(ctx context.Context, user, query string, now time.Time) (string, error) {
	return s.startPriceCheck(ctx, user, query, false, now)
}

// StartPriceCheckWithBids is StartPriceCheck for a check that also wants the
// bids of its bid listings (price_bids.go).
func (s *Store) StartPriceCheckWithBids(ctx context.Context, user, query string, now time.Time) (string, error) {
	return s.startPriceCheck(ctx, user, query, true, now)
}

func (s *Store) startPriceCheck(ctx context.Context, user, query string, bids bool, now time.Time) (string, error) {
	var id string
	err := s.InTx(ctx, func(q *db.Queries) error {
		if err := expirePriceChecks(ctx, q, now); err != nil {
			return err
		}
		if err := q.DeleteOldSearchJobs(ctx, now.Add(-PriceCheckRetention)); err != nil {
			return err
		}
		open, err := q.OpenSearchJobs(ctx, UserParam(user))
		if err != nil {
			return err
		}
		if open > 0 {
			return ErrPriceCheckBusy
		}
		recent, err := q.RecentSearchJobs(ctx, db.RecentSearchJobsParams{UserID: UserParam(user), Since: now.Add(-time.Hour)})
		if err != nil {
			return err
		}
		if recent >= PriceChecksPerHour {
			return ErrPriceCheckLimit
		}
		id, err = q.InsertSearchJob(ctx, db.InsertSearchJobParams{UserID: UserParam(user), Query: query, Bids: bids, CreatedAt: now})
		return err
	})
	// Two at the same time: the unique index lets one in.
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return "", ErrPriceCheckBusy
	}
	return id, err
}

// WithWatchesLocked runs fn in a transaction that no other one doing the same
// runs alongside, for the watch limits.
func (s *Store) WithWatchesLocked(ctx context.Context, fn func(q *db.Queries) error) error {
	return s.InTx(ctx, func(q *db.Queries) error {
		if err := q.LockWatchLimits(ctx); err != nil {
			return err
		}
		return fn(q)
	})
}

// WithSenderLock runs fn when no other web copy is sending alerts, and
// reports whether it ran.
func (s *Store) WithSenderLock(ctx context.Context, fn func() error) (bool, error) {
	return s.withConnectionLock(ctx, (*db.Queries).TryLockSender, (*db.Queries).UnlockSender, fn)
}

// withConnectionLock runs fn holding an advisory lock that belongs to one
// connection, which stays out of the pool meanwhile, and reports whether it ran.
func (s *Store) withConnectionLock(ctx context.Context, try func(*db.Queries, context.Context) (bool, error), unlock func(*db.Queries, context.Context) error, fn func() error) (bool, error) {
	conn, err := s.DB.Acquire(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Release()
	q := db.New(conn)
	locked, err := try(q, ctx)
	if err != nil || !locked {
		return false, err
	}
	defer func() {
		if err := unlock(q, context.WithoutCancel(ctx)); err != nil {
			// The lock goes with the connection, so do not reuse it.
			conn.Conn().Close(context.WithoutCancel(ctx))
		}
	}()
	return true, fn()
}

func expirePriceChecks(ctx context.Context, q *db.Queries, now time.Time) error {
	return q.ExpireSearchJobs(ctx, db.ExpireSearchJobsParams{
		Error: NoteOf(i18n.E("scraper.price_check_no_scraper")), Now: now,
		PendingBefore: now.Add(-PriceCheckTimeout), RunningBefore: now.Add(-PriceCheckRunTimeout),
	})
}

// PriceCheck is a price check as the browser polls it.
type PriceCheck struct {
	ID     string          `json:"id"`
	Status string          `json:"status"`
	Result json.RawMessage `json:"result,omitempty"`
	// Error is a note (see NoteOf); the web app writes it in the reader's
	// language, with its key as Code.
	Error string `json:"error,omitempty"`
	Code  string `json:"code,omitempty"`
	// FinishedAt is when the scraper stored the result, before the bids.
	FinishedAt *time.Time `json:"-"`
}

// ErrPriceCheckNotFound means the price check does not exist or belongs to
// another account.
var ErrPriceCheckNotFound = i18n.E("web.price_check_not_found")

// GetPriceCheck returns one of user's price checks.
func (s *Store) GetPriceCheck(ctx context.Context, user, id string, now time.Time) (PriceCheck, error) {
	if err := expirePriceChecks(ctx, s.Queries, now); err != nil {
		return PriceCheck{}, err
	}
	job, err := s.Queries.GetSearchJob(ctx, db.GetSearchJobParams{ID: id, UserID: UserParam(user)})
	if errors.Is(err, pgx.ErrNoRows) {
		return PriceCheck{}, ErrPriceCheckNotFound
	}
	if err != nil {
		return PriceCheck{}, err
	}
	return PriceCheck{ID: job.ID, Status: job.Status, Result: job.Result, Error: job.Error, FinishedAt: job.FinishedAt}, nil
}

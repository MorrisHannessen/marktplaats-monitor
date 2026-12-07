package scraper

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/deals"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/scam"
	"marktplaats-monitor/internal/store"
)

// Scraper claims work from Postgres and does it: the checks of due watches,
// and price checks. Several scrapers can run at once, each with its own ID
// (and later its own IP address); Postgres makes sure two of them never
// check the same watch, and spaces the searches of each one.
type Scraper struct {
	Store     *store.Store // with this scraper's ID and no watch
	Searcher  marktplaats.Searcher
	Inspector marktplaats.ListingInspector // Optional; nil turns the seller checks off.
	Judge     scam.ScamJudge               // Optional; nil, or not Usable now, turns the AI check off.
	Logger    *slog.Logger
	Now       func() time.Time
	Sleep     func(context.Context, time.Duration) error
	// Idle is how long to wait before looking for work again when there was
	// none; one second by default.
	Idle time.Duration
	// AliveFile, when set, is touched after every heartbeat that reached
	// Postgres; the container health check reads its age (see Alive).
	AliveFile string

	// lastPriceCheck is when this scraper last ran a price check (unix
	// nanoseconds), 0 once a watch had its turn after it: then a due watch
	// goes first, for one slot, so price checks cannot crowd watches out.
	lastPriceCheck atomic.Int64
	// skipRequested is set after a "check now": the next claim takes the
	// watch due longest, so requested checks cannot crowd out the schedule.
	skipRequested atomic.Bool
}

func (s *Scraper) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Scraper) sleep(ctx context.Context, d time.Duration) error {
	if s.Sleep != nil {
		return s.Sleep(ctx, d)
	}
	return marktplaats.WaitContext(ctx, d)
}

func (s *Scraper) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

// Run checks watches and runs price checks until ctx ends. Price checks have
// a loop of their own, so a user waiting for one does not wait for the seller
// and AI checks of a watch; both loops take turns in the request slot.
func (s *Scraper) Run(ctx context.Context) {
	s.logger().Warn("unofficial Marktplaats endpoint; intervals are not a published rate limit", "scraper_id", s.Store.ScraperID)
	var wg sync.WaitGroup
	wg.Go(func() { s.loop(ctx, s.CheckDue) })
	wg.Go(func() { s.loop(ctx, s.RunPriceCheck) })
	wg.Go(func() { s.heartbeat(ctx) })
	wg.Wait()
}

// HeartbeatInterval is how often a running scraper says so.
const HeartbeatInterval = 30 * time.Second

// heartbeat tells the dashboard, and the container health check, every
// HeartbeatInterval that this scraper runs and reaches Postgres.
func (s *Scraper) heartbeat(ctx context.Context) {
	for {
		err := s.Store.Heartbeat(ctx)
		if err == nil && s.AliveFile != "" {
			err = touch(s.AliveFile, s.now())
		}
		if err != nil && ctx.Err() == nil {
			s.logger().Error("scraper heartbeat", "error", err)
		}
		if marktplaats.WaitContext(ctx, HeartbeatInterval) != nil {
			return
		}
	}
}

func (s *Scraper) loop(ctx context.Context, step func(context.Context) (bool, error)) {
	idle := s.Idle
	if idle <= 0 {
		idle = time.Second
	}
	for ctx.Err() == nil {
		worked, err := step(ctx)
		if err != nil && ctx.Err() == nil && !errors.Is(err, store.ErrSettingsChanged) {
			s.logger().Error("scraper", "error", err)
		}
		// After an error too, so one that persists does not spin.
		if (!worked || err != nil) && s.sleep(ctx, idle) != nil {
			return
		}
	}
}

// CheckDue claims the watch that is due first and checks it. It reports
// whether there was one.
func (s *Scraper) CheckDue(ctx context.Context) (bool, error) {
	_, err := s.check(ctx, "")
	if errors.Is(err, store.ErrNotDue) {
		return false, nil
	}
	return true, err
}

// CheckWatch checks one watch when it is due, also when it is paused (the
// once command). It returns store.ErrNotDue when it is not.
func (s *Scraper) CheckWatch(ctx context.Context, id string) (store.CollectionResult, error) {
	return s.check(ctx, id)
}

func (s *Scraper) check(ctx context.Context, only string) (store.CollectionResult, error) {
	claimed, err := s.Store.ClaimWatch(ctx, s.now(), store.ClaimOptions{
		Only: only, YieldToPriceChecks: s.lastPriceCheck.Load() == 0, PreferRequested: !s.skipRequested.Load(),
	})
	if claimed.ID == "" {
		return store.CollectionResult{}, err
	}
	s.lastPriceCheck.Store(0)
	s.skipRequested.Store(claimed.Requested)
	watch := s.Store.ForWatch(claimed.ID)
	defer func() {
		// Also on shutdown: another scraper may take the watch at once.
		if err := watch.FinishWatch(context.WithoutCancel(ctx), claimed); err != nil {
			s.logger().Error("release watch", "watch_id", claimed.ID, "error", err)
		}
	}()
	var result store.CollectionResult
	if err == nil { // otherwise its settings cannot be used: it waits a full interval
		runner := &Runner{Store: watch, Searcher: s.Searcher, Inspector: s.Inspector, Judge: s.Judge, Config: claimed.Config,
			Claim: claimed, Logger: s.Logger, Now: s.Now}
		result, err = runner.Cycle(ctx)
	}
	if err != nil && ctx.Err() == nil && !errors.Is(err, store.ErrSettingsChanged) {
		if setErr := watch.SetWatchError(context.WithoutCancel(ctx), store.NoteOf(err)); setErr != nil {
			err = errors.Join(err, setErr)
		}
	}
	return result, err
}

// priceCheckFailed is what the browser shows when the search failed, as a
// note (store.NoteOf), so each reader gets it in their language.
var priceCheckFailed = store.NoteOf(i18n.E("scraper.price_check_failed"))

// RunPriceCheck claims the oldest waiting price check and runs it: one search
// for up to 100 recent listings, without touching any watch. It reports
// whether there was one.
func (s *Scraper) RunPriceCheck(ctx context.Context) (bool, error) {
	// After a price check a due watch goes first, but only for about one
	// slot: a watch check that runs long does not hold price checks up.
	if last := s.lastPriceCheck.Load(); last != 0 && s.now().Sub(time.Unix(0, last)) < 2*store.SharedRequestGap {
		if due, err := s.Store.WatchDue(ctx); err != nil || due {
			return false, err
		}
	}
	job, err := s.Store.ClaimPriceCheck(ctx, s.now())
	if errors.Is(err, store.ErrNotDue) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	s.lastPriceCheck.Store(s.now().UnixNano())
	finish := func(result any, failure string) error {
		return s.Store.FinishPriceCheck(context.WithoutCancel(ctx), job.ID, result, failure, s.now())
	}
	search := config.DefaultConfig().Search
	search.Query, search.Discovery, search.SortBy, search.SortOrder, search.Limit = job.Query, "manual", "SORT_INDEX", "DECREASING", 100
	logger := s.logger().With("job_id", job.ID)
	// Sellers who objected are left out of the logs, of what is stored and of
	// the result.
	searched, err := SearchWithLogs(ctx, s.Searcher, search, logger, s.Store.WithoutSkippedSellers)
	if errors.Is(err, ErrKeep) {
		return true, errors.Join(err, finish(nil, priceCheckFailed))
	}
	if err != nil {
		if ctx.Err() != nil {
			return true, finish(nil, store.NoteOf(i18n.E("scraper.price_check_stopped")))
		}
		// Unlike a watch's search, a failed price check never stops the
		// scraper: any account can start one, with any text. It waits
		// instead, at least five minutes; a watch's search stops it when
		// Marktplaats really refuses.
		delay := 5 * time.Minute
		var requestErr *marktplaats.RequestError
		if errors.As(err, &requestErr) {
			delay = max(delay, requestErr.RetryAfter)
		}
		return true, errors.Join(err, s.Store.Failure(store.NoteOf(err), false, s.now().Add(delay)), finish(nil, priceCheckFailed))
	}
	if err := s.Store.PriceCheckSucceeded(ctx); err != nil {
		logger.ErrorContext(ctx, "reset failed searches", "error", err)
	}
	fetchedAt := s.now()
	// What the search returned is kept like any other search; losing it does
	// not change the price check.
	if err := s.Store.StorePriceCheckSearch(ctx, job.ID, search, searched, fetchedAt); err != nil {
		logger.ErrorContext(ctx, "price check search could not be stored", "error", err)
	}
	result := deals.AssessPriceCheck(job.Query, searched.Products, fetchedAt)
	// The price is shown first; the bids follow, read from the listing pages.
	bidItems := result.BidItems()
	read := bidItems[:0]
	if job.Bids && s.Inspector != nil {
		read = bidItems[:min(len(bidItems), MaxBidPages)]
	}
	for _, it := range read {
		it.BidState = deals.BidsWaiting
	}
	result.BidsWaiting = len(read) > 0
	if err := finish(result, ""); err != nil || len(read) == 0 {
		return true, err
	}
	return true, s.readBids(ctx, job.ID, &result, read, logger)
}

// MaxBidPages is how many listing pages one price check reads for bids: at
// the inspector's pace, a little over a minute.
const MaxBidPages = 25

// readBids reads the bids of a finished price check's bid listings, reusing
// the ones read in the last store.ListingBidsAge, and stores the check again
// after each page so the page shows them as they come. It stops early when
// another price check waits for this scraper, or Marktplaats refuses; the
// listings it didn't read say so.
func (s *Scraper) readBids(ctx context.Context, jobID string, result *deals.PriceCheck, items []*deals.PriceItem, logger *slog.Logger) error {
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	recent, err := s.Store.RecentListingBids(ctx, ids, s.now().Add(-store.ListingBidsAge))
	if err != nil && ctx.Err() == nil {
		logger.ErrorContext(ctx, "read stored bids", "error", err)
	}
	for _, it := range items {
		if bids, ok := recent[it.ID]; ok {
			it.SetBids(bids)
		}
	}
	// A write that fails stops the reading, but the last write still runs:
	// the page doesn't wait for bids that won't come.
	var failed error
	update := func() bool {
		failed = s.Store.UpdatePriceCheck(ctx, jobID, result)
		return failed == nil
	}
	read := 0
	if len(recent) > 0 && !update() {
		items = nil
	}
	for _, it := range items {
		if it.BidState != deals.BidsWaiting {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		if waiting, err := s.Store.PriceCheckWaiting(ctx, s.now()); err != nil || waiting {
			break
		}
		check, err := s.Inspector.CheckListing(ctx, it.Product)
		if err != nil {
			logger.InfoContext(ctx, "bids skipped", "item_id", it.ID, "reason", err.Error())
			if errors.Is(err, marktplaats.ErrListingUnreadable) {
				it.BidState = deals.BidsUnread
				continue
			}
			break // paused, refused or stopping: no more pages now
		}
		read++
		it.SetBids(check.Bids)
		if err := s.Store.SaveListingBids(ctx, it.ID, check.Bids, s.now()); err != nil && ctx.Err() == nil {
			logger.ErrorContext(ctx, "save bids", "item_id", it.ID, "error", err)
		}
		if !update() {
			break
		}
	}
	if errors.Is(failed, store.ErrPriceCheckNotFound) {
		return nil // deleted meanwhile: nothing to finish
	}
	result.StopWaitingForBids()
	logger.InfoContext(ctx, "price check bids read", "pages", read, "reused", len(recent), "listings", len(items))
	// Also when stopping: the page stops waiting for bids. A check this
	// misses is ended by its readers after store.BidsGiveUp.
	err = s.Store.UpdatePriceCheck(context.WithoutCancel(ctx), jobID, result)
	return errors.Join(ignoreGone(failed), ignoreGone(err))
}

// ignoreGone: a price check deleted meanwhile needs no more bids.
func ignoreGone(err error) error {
	if errors.Is(err, store.ErrPriceCheckNotFound) {
		return nil
	}
	return err
}

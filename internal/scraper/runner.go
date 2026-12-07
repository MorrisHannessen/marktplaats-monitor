// Package scraper is the scraper service: it claims due watches and price
// checks from Postgres, searches Marktplaats, runs the scam checks and saves
// what it found. It is the only part of the app that calls marktplaats.nl.
package scraper

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/scam"
	"marktplaats-monitor/internal/store"
)

// Runner runs one check of a watch this scraper claimed: the search, the
// listings it found and the alerts they raise, then the scam checks. The web
// app sends the alerts.
type Runner struct {
	Store     *store.Store // for the watch, with this scraper's ID
	Searcher  marktplaats.Searcher
	Inspector marktplaats.ListingInspector // Optional; nil turns the seller checks off.
	Judge     scam.ScamJudge               // Optional; nil, or not Usable now, turns the AI check off.
	Config    config.Config
	// Claim is the claim of the watch. The results are only saved while it
	// holds the watch at the same revision; a zero claim saves them anyway.
	Claim  store.ClaimedWatch
	Logger *slog.Logger
	Now    func() time.Time
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Runner) logger() *slog.Logger {
	logger := r.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return logger.With("watch_id", r.Store.WatchID)
}

// Cycle runs the check. A refused or failed search makes this scraper wait
// or stops it; ErrSettingsChanged means the settings changed meanwhile, and
// nothing was saved.
func (r *Runner) Cycle(ctx context.Context) (store.CollectionResult, error) {
	var result store.CollectionResult
	interval := time.Duration(r.Config.Monitor.IntervalSeconds) * time.Second
	search, err := r.Store.DiscoverySearch(r.Config)
	if err != nil {
		return result, err
	}
	logger := r.logger()
	// Sellers who objected are dropped before anything about them is logged
	// or stored.
	searched, err := SearchWithLogs(ctx, r.Searcher, search, logger, r.Store.WithoutSkippedSellers)
	if err != nil {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if errors.Is(err, ErrKeep) {
			return result, err
		}
		return result, r.searchFailed(ctx, err, interval)
	}
	fetchedAt := r.now()
	result, err = r.Store.RecordClaimed(ctx, searched.Products, r.Config, r.Claim, fetchedAt)
	if errors.Is(err, store.ErrSettingsChanged) {
		logger.InfoContext(ctx, "settings changed during the check; results discarded")
		return result, err
	}
	if err != nil {
		logger.ErrorContext(ctx, "search results could not be saved", "error", err)
		return result, err
	}
	// The record of the search itself is history, not state: losing it only
	// leaves a gap in what was asked.
	if err := r.Store.LogSearch(ctx, search, searched, fetchedAt); err != nil {
		logger.ErrorContext(ctx, "search could not be logged", "error", err)
	}
	logger.InfoContext(ctx, "search complete", "query", search.Query, "fetched", result.Fetched, "new_ids", result.New, "queued_alerts", result.Queued, "baseline", result.Baseline)
	if result.Fetched >= r.Config.Search.Limit {
		logger.InfoContext(ctx, "search window full; listings outside this window can be missed", "limit", r.Config.Search.Limit)
	}
	r.checkSellers(ctx, logger)
	return result, nil
}

// searchFailed records a failed search on the watch and the scraper. When
// Marktplaats asks to wait, the scraper waits, longer after every failure in a
// row; any other failure stops it until someone resumes it.
func (r *Runner) searchFailed(ctx context.Context, err error, interval time.Duration) error {
	var requestErr *marktplaats.RequestError
	if errors.As(err, &requestErr) && requestErr.RetryAfter > 0 {
		failures, failuresErr := r.Store.ScraperFailures(ctx)
		if failuresErr != nil {
			return errors.Join(err, failuresErr)
		}
		delay := max(interval, requestErr.RetryAfter, time.Duration(60*(1<<min(failures+1, 6)))*time.Second)
		return errors.Join(err, r.Store.Failure(store.NoteOf(err), false, r.now().Add(delay)))
	}
	return errors.Join(err, r.Store.Failure(store.NoteOf(err), true, time.Time{}))
}

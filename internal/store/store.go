package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/deals"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/products"
	"marktplaats-monitor/internal/secrets"
)

// Store is the app's data: Postgres for what the app decides (watches,
// alerts, accounts, check results) and MongoDB for what Marktplaats returns
// (listings, sellers, searches). One Store serves one watch; ForWatch gives
// the same databases for another.
type Store struct {
	DB      *pgxpool.Pool
	Queries *db.Queries
	Mongo   *products.Store
	// WatchID is the Postgres ID of the watch, "" for a store that serves what
	// all watches share (see ForWatch).
	WatchID string
	// ScraperID names the scraper this process is (see the scrapers table),
	// "" in the web app, which never calls marktplaats.nl.
	ScraperID string
	// Clock replaces the database's time in the line of watches (PickWatch,
	// ClaimWatch, WatchDue) for tests that move their own clock. Nil, the
	// database's clock_timestamp(), everywhere else (#121).
	Clock func() time.Time
	// Keys seal and open the credentials in Postgres. Nil for a command that
	// doesn't need them.
	Keys *secrets.Keys
	// ScraperKey seals and opens only the scrapers' copy of the OpenAI key
	// (#137). The app writes the copy with it; a scraper opens it, without the
	// app key. Nil where neither happens.
	ScraperKey *secrets.Keys
	// SessionLive is MARKTPLAATS_SESSION_LIVE: off (the zero value), no
	// Marktplaats session is connected (#74).
	SessionLive bool
	// MailOff is MAIL_ENABLED=false: email is switched off, so nothing goes
	// into the outbox (queueEmail), and sign-up makes the account at once
	// (SignupWithoutEmail).
	MailOff bool
	// BuyerLimits are the AI buyer's caps per account (#83); zero takes the
	// defaults. OpenStore reads them from the environment.
	BuyerLimits BuyerLimits
	// DealCache keeps assessed deal lists for a short while (#111); nil, as
	// in tests and the scrapers, assesses on every call.
	DealCache *DealCache
	// DryRunStarts makes every negotiation that starts a dry run: the web
	// app sets it while BUYER_SEND_ENABLED is off (#83), so a start from an
	// alert (#79) sends nothing until the sender runs.
	DryRunStarts bool
	// ChatUnlinked tells a Telegram chat that a clean-up unlinked it (#107):
	// a password change or reset, Overal uitloggen, an undone email change,
	// an admin's Uitloggen. The web app sets it; nil sends nothing.
	ChatUnlinked func(ctx context.Context, chat UnlinkedChat)
	// MailBudget is how many emails may be queued in total (#106); the zero
	// value is none.
	MailBudget MailBudget
	// mailRefused are the budget's refusals not written yet; shared by the
	// stores ForWatch makes.
	mailRefused *mailRefusals
}

// DefaultScraperID is the SCRAPER_ID of a scraper that does not set one.
// Every search a scraper makes shares its request slot, as it shares one IP
// address.
const DefaultScraperID = "scraper"

// SharedRequestGap is the time between two searches of one scraper.
const SharedRequestGap = 60 * time.Second

// OpenStore returns a store for no watch in particular; ForWatch gives the same
// databases for one. A scraper (scraperID not "") registers itself.
func OpenStore(ctx context.Context, pool *pgxpool.Pool, mongo *products.Store, scraperID string, keys *secrets.Keys) (*Store, error) {
	q := db.New(pool)
	if scraperID != "" {
		if err := q.EnsureScraper(ctx, scraperID); err != nil {
			return nil, fmt.Errorf("register scraper: %w", err)
		}
	}
	limits, err := BuyerLimitsFromEnv(os.Getenv)
	if err != nil {
		return nil, err
	}
	return &Store{DB: pool, Queries: q, Mongo: mongo, ScraperID: scraperID, Keys: keys, BuyerLimits: limits, mailRefused: &mailRefusals{}}, nil
}

func (s *Store) ForWatch(id string) *Store {
	copy := *s
	copy.WatchID = id
	return &copy
}

// InTx runs fn in one Postgres transaction.
func (s *Store) InTx(ctx context.Context, fn func(q *db.Queries) error) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error { return fn(s.Queries.WithTx(tx)) })
}

// Status is a watch as the dashboard shows it. The scraper fields are those
// of all scrapers together (see SharedStatus).
type Status struct {
	Products        int    `json:"products"`
	PendingAlerts   int    `json:"pending_alerts"`
	SentAlerts      int    `json:"sent_alerts"`
	NextPollMS      int64  `json:"next_poll_ms"`
	LastSuccessMS   int64  `json:"last_success_ms"`
	LastError       string `json:"last_error"`
	BlockedReason   string `json:"blocked_reason"`
	Failures        int    `json:"consecutive_failures"`
	TelegramRetryMS int64  `json:"telegram_retry_ms"`
	// A scraper is checking the watch now.
	Checking bool `json:"-"`
	// Someone asked for a check that no scraper has started yet.
	CheckRequested bool `json:"-"`
	// What the last successful check found; nil before the first.
	LastResult *CollectionResult `json:"-"`
}

// unixMS is t in Unix milliseconds, 0 for none: how the API reports times.
func unixMS(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.UnixMilli()
}

func timePtr(t time.Time) *time.Time { return &t }

// Status reports this watch, or only the scrapers when there is no watch.
func (s *Store) Status() (Status, error) {
	shared, err := s.SharedStatus()
	if err != nil {
		return Status{}, err
	}
	return s.StatusWith(shared)
}

// StatusWith is Status with the scrapers' status already read.
func (s *Store) StatusWith(shared SharedStatus) (Status, error) {
	ctx := context.Background()
	out := Status{NextPollMS: shared.NextRequestMS, LastError: shared.LastError, BlockedReason: shared.BlockedReason, Failures: shared.Failures}
	if s.WatchID == "" {
		return out, nil
	}
	row, err := s.Queries.WatchStatus(ctx, s.WatchID)
	if err != nil {
		return Status{}, err
	}
	out.Products, out.PendingAlerts, out.SentAlerts = int(row.Products), int(row.PendingAlerts), int(row.SentAlerts)
	out.NextPollMS = max(row.NextPollAt.UnixMilli(), shared.NextRequestMS)
	out.LastSuccessMS, out.LastError, out.TelegramRetryMS = unixMS(row.LastSuccessAt), row.LastError, unixMS(row.TelegramRetryAt)
	out.Checking = row.LockedUntil != nil && row.LockedUntil.After(time.Now())
	out.CheckRequested = row.CheckRequestedAt != nil
	if row.LastFetched != nil && row.LastNew != nil && row.LastQueued != nil {
		out.LastResult = &CollectionResult{Fetched: int(*row.LastFetched), New: int(*row.LastNew), Queued: int(*row.LastQueued)}
	}
	return out, nil
}

// Failure records a failed search on this scraper, and on every other one
// that searches from the same address (SetEgress). A block stops them until
// someone resumes them; otherwise they wait until next.
func (s *Store) Failure(message string, blocked bool, next time.Time) error {
	ctx := context.Background()
	if blocked {
		return s.Queries.BlockScraper(ctx, db.BlockScraperParams{ID: s.ScraperID, Reason: message})
	}
	return s.Queries.ScraperFailed(ctx, db.ScraperFailedParams{ID: s.ScraperID, LastError: message, NextRequestAt: next})
}

// Resume clears the stop reason of every scraper and the errors of every
// watch. The waits the scrapers were given stay.
func (s *Store) Resume() error {
	ctx := context.Background()
	// Watches before scrapers, in the order a check's results are saved, so
	// the two cannot deadlock.
	return s.InTx(ctx, func(q *db.Queries) error {
		if err := q.ClearWatchErrors(ctx); err != nil {
			return err
		}
		return q.ResumeScrapers(ctx)
	})
}

// TelegramRetryAt is when Telegram may be asked again after it asked to
// wait; zero when it did not.
func (s *Store) TelegramRetryAt(ctx context.Context) (time.Time, error) {
	at, err := s.Queries.TelegramRetryAt(ctx)
	if err != nil || at == nil {
		return time.Time{}, err
	}
	return *at, nil
}

func (s *Store) TelegramDelay(until time.Time) error {
	return s.Queries.SetTelegramRetry(context.Background(), &until)
}

type CollectionResult struct {
	Fetched  int  `json:"fetched"`
	New      int  `json:"new"`
	Queued   int  `json:"queued"`
	Baseline bool `json:"baseline"`
}

// Record saves the products a search for this watch returned at now: the
// listings and sellers in MongoDB first, then in one Postgres transaction what
// this watch saw, its deal list and the alerts to send. The MongoDB writes are
// upserts, so a crash in between only leaves listings that the next cycle
// records again.
func (s *Store) Record(ctx context.Context, found []marktplaats.Product, cfg config.Config, now time.Time) (CollectionResult, error) {
	return s.record(ctx, found, cfg, ClaimedWatch{}, now)
}

// ErrSettingsChanged means the watch's settings changed, or it was archived,
// while a scraper checked it, so the check's results were not saved.
var ErrSettingsChanged = errors.New("the settings changed during the check; its results were discarded")

// RecordClaimed is Record for the check of a watch this scraper claimed. When
// the watch has another revision by now, or the claim no longer holds it,
// nothing is saved in Postgres and it returns ErrSettingsChanged. A zero
// claim saves without that check.
func (s *Store) RecordClaimed(ctx context.Context, found []marktplaats.Product, cfg config.Config, claim ClaimedWatch, now time.Time) (CollectionResult, error) {
	return s.record(ctx, found, cfg, claim, now)
}

func (s *Store) record(ctx context.Context, found []marktplaats.Product, cfg config.Config, claim ClaimedWatch, now time.Time) (CollectionResult, error) {
	r := CollectionResult{Fetched: len(found)}
	if s.WatchID == "" {
		return r, errors.New("record: this store serves no watch")
	}
	if err := s.storeProducts(ctx, found, now); err != nil {
		return r, fmt.Errorf("store listings: %w", err)
	}
	key := cfg.Search.Key()
	// The same listings in the same order for every scraper, so two that save
	// overlapping results (seller_messages is unique per listing) cannot
	// deadlock.
	found = slices.SortedFunc(slices.Values(found), func(a, b marktplaats.Product) int { return strings.Compare(a.ID, b.ID) })
	err := s.InTx(ctx, func(q *db.Queries) error {
		r = CollectionResult{Fetched: len(found)}
		if claim.Revision > 0 {
			current, err := q.LockClaimedWatch(ctx, db.LockClaimedWatchParams{ID: s.WatchID, ScraperID: s.ScraperID, LockedUntil: claim.LockedUntil})
			if errors.Is(err, pgx.ErrNoRows) || err == nil && current != claim.Revision {
				return ErrSettingsChanged
			}
			if err != nil {
				return err
			}
		}
		_, err := q.GetWatchSearch(ctx, db.GetWatchSearchParams{WatchID: s.WatchID, SearchKey: key})
		if errors.Is(err, pgx.ErrNoRows) {
			r.Baseline = true
		} else if err != nil {
			return err
		}
		ids := make([]string, 0, len(found))
		for _, p := range found {
			ids = append(ids, p.ID)
		}
		rows, err := q.WatchListingsByItem(ctx, db.WatchListingsByItemParams{WatchID: s.WatchID, ItemIds: ids})
		if err != nil {
			return err
		}
		previous := make(map[string]db.WatchListing, len(rows))
		for _, row := range rows {
			previous[row.ItemID] = row
		}
		// The watch's own rows first: its deals and alerts point to them.
		for _, p := range found {
			distance := int32Ptr(p.DistanceMeters)
			if _, seen := previous[p.ID]; seen {
				err = q.UpdateWatchListing(ctx, db.UpdateWatchListingParams{WatchID: s.WatchID, ItemID: p.ID, SeenAt: now, PriceCents: p.PriceCents, PriceType: p.PriceType, DistanceM: distance})
			} else {
				err = q.InsertWatchListing(ctx, db.InsertWatchListingParams{WatchID: s.WatchID, ItemID: p.ID, SeenAt: now, PriceCents: p.PriceCents, PriceType: p.PriceType, DistanceM: distance})
			}
			if err != nil {
				return err
			}
		}
		assessed, err := s.recordDeals(ctx, q, found, cfg, now)
		if err != nil {
			return err
		}
		for _, p := range found {
			old, seen := previous[p.ID]
			isNew := !seen
			if isNew {
				r.New++
			}
			if isNew && !r.Baseline && (!cfg.Search.SmartDeals() || assessed[p.ID].Facts.Eligible) {
				if err := s.recordSellerDraft(ctx, q, p, cfg, now); err != nil {
					return err
				}
			}
			if !cfg.Notifications.Enabled || r.Baseline && !cfg.Monitor.NotifyExisting || !deals.AlertMatches(cfg, p) || cfg.Search.SmartDeals() && !assessed[p.ID].Facts.Eligible {
				continue
			}
			kind := ""
			switch {
			case isNew:
				kind = "new"
			case cfg.Search.SmartDeals() && cfg.Notifications.MaxPrice != nil && p.PriceCents != nil && old.PriceCents != nil && (old.PriceType == "FIXED" || old.PriceType == "MIN_BID" && cfg.DealRules().BidFrom && *old.PriceCents > cfg.DealRules().FakePriceCents) && *old.PriceCents > int64(*cfg.Notifications.MaxPrice) && *p.PriceCents <= int64(*cfg.Notifications.MaxPrice):
				// Crossing the user's ceiling matters even when the drop is only a cent.
				kind = "target"
			case cfg.Notifications.NotifyOnPriceDrop && p.PriceCents != nil && old.PriceCents != nil && *p.PriceCents < *old.PriceCents:
				reference := *old.PriceCents
				if old.AlertAnchorCents != nil {
					reference = *old.AlertAnchorCents
				}
				if reference > *p.PriceCents && reference-*p.PriceCents >= int64(cfg.Notifications.MinPriceDrop) {
					kind = "drop"
				}
			}
			if kind == "" {
				continue
			}
			event := kind + ":" + p.ID
			if kind != "new" {
				event = fmt.Sprintf("%s:%d", event, *p.PriceCents)
			}
			n, err := q.InsertAlert(ctx, db.InsertAlertParams{WatchID: s.WatchID, ItemID: p.ID, Kind: kind, EventKey: event, SearchKey: key, PriceCents: p.PriceCents, PriceType: p.PriceType, CreatedAt: now})
			if err != nil {
				return err
			}
			r.Queued += int(n)
			if n > 0 {
				if err = q.SetAlertAnchor(ctx, db.SetAlertAnchorParams{WatchID: s.WatchID, ItemID: p.ID, AlertAnchorCents: p.PriceCents}); err != nil {
					return err
				}
			}
		}
		if err = q.AddWatchSearch(ctx, db.AddWatchSearchParams{WatchID: s.WatchID, SearchKey: key, BaselineAt: now}); err != nil {
			return err
		}
		if s.ScraperID != "" {
			if err = q.ScraperSucceeded(ctx, s.ScraperID); err != nil {
				return err
			}
		}
		return q.WatchSucceeded(ctx, db.WatchSucceededParams{ID: s.WatchID, At: &now, Fetched: int32Ptr(&r.Fetched), New: int32Ptr(&r.New), Queued: int32Ptr(&r.Queued)})
	})
	return r, err
}

func int32Ptr(v *int) *int32 {
	if v == nil {
		return nil
	}
	n := int32(*v)
	return &n
}

type Alert struct {
	// ID is the alert's row; EventID its key within the watch.
	ID      string
	EventID string
	// Product is the listing with the price and price type that triggered the
	// alert; Current has the ones this watch saw last.
	Product   marktplaats.Product
	Current   marktplaats.Product
	SearchKey string
	CreatedMS int64
}

func (s *Store) Pending() ([]Alert, error) {
	return s.PendingOrdered(false)
}

func (s *Store) PendingOrdered(priceFirst bool) ([]Alert, error) {
	ctx := context.Background()
	if s.WatchID == "" {
		return []Alert{}, nil
	}
	rows, err := s.Queries.PendingAlerts(ctx, db.PendingAlertsParams{WatchID: s.WatchID, PriceFirst: priceFirst})
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ItemID)
	}
	found, err := s.loadProducts(ctx, ids, true)
	if err != nil {
		return nil, err
	}
	alerts := []Alert{}
	for _, row := range rows {
		p, ok := found[row.ItemID]
		if !ok {
			// Without the listing there is nothing to send; left pending, it
			// would hold a place in every batch of 20.
			if err := s.Finish(row.EventKey, "cancelled"); err != nil {
				return nil, err
			}
			continue
		}
		current := withWatchView(p, row.CurrentPriceCents, row.CurrentPriceType, row.CurrentDistanceM)
		alerted := current
		alerted.PriceCents, alerted.PriceType = row.PriceCents, row.PriceType
		alerts = append(alerts, Alert{ID: row.ID, EventID: row.EventKey, Product: alerted, Current: current, SearchKey: row.SearchKey, CreatedMS: row.CreatedAt.UnixMilli()})
	}
	return alerts, nil
}

func (s *Store) Finish(event, state string) error {
	return s.Queries.FinishAlert(context.Background(), db.FinishAlertParams{WatchID: s.WatchID, EventKey: event, State: state, FinishedAt: timePtr(time.Now())})
}

// SendError is a failure of the send function given to SendAlert, as
// opposed to one of the database.
type SendError struct{ Err error }

func (e *SendError) Error() string { return e.Err.Error() }
func (e *SendError) Unwrap() error { return e.Err }

// SendAlert sends a pending alert with send while the alert is locked, and
// marks it sent when send succeeds. It reports false, without sending, when
// another web copy is sending it or it is no longer pending. With a revision,
// it returns ErrSettingsChanged instead of sending when the watch has another
// one by now, or its alerts are off, and a settings save waits for the send.
// When send fails the alert stays pending, and the error is a *SendError.
func (s *Store) SendAlert(ctx context.Context, event string, revision int64, send func() error) (bool, error) {
	claimed := false
	// A message Telegram accepted is marked sent even during shutdown.
	dbCtx := context.WithoutCancel(ctx)
	err := s.InTx(dbCtx, func(q *db.Queries) error {
		if revision > 0 {
			current, err := q.SendingAlertsWatch(dbCtx, s.WatchID)
			if errors.Is(err, pgx.ErrNoRows) || err == nil && current != revision {
				return ErrSettingsChanged
			}
			if err != nil {
				return err
			}
		}
		n, err := q.LockPendingAlert(dbCtx, db.LockPendingAlertParams{WatchID: s.WatchID, EventKey: event})
		if err != nil || n == 0 {
			return err
		}
		claimed = true
		if err := send(); err != nil {
			return &SendError{err}
		}
		return q.FinishAlert(dbCtx, db.FinishAlertParams{WatchID: s.WatchID, EventKey: event, State: "sent", FinishedAt: timePtr(time.Now())})
	})
	return claimed, err
}

// Products lists this watch's listings, newest first, as this watch last saw
// them.
func (s *Store) Products(limit, offset int) ([]marktplaats.Product, error) {
	ctx := context.Background()
	if s.WatchID == "" || offset > math.MaxInt32 {
		return []marktplaats.Product{}, nil
	}
	rows, err := s.Queries.WatchListingsPage(ctx, db.WatchListingsPageParams{WatchID: s.WatchID, RowLimit: int32(limit), RowOffset: int32(offset)})
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ItemID)
	}
	found, err := s.loadProducts(ctx, ids, true)
	if err != nil {
		return nil, err
	}
	out := make([]marktplaats.Product, 0, len(rows))
	for _, row := range rows {
		if p, ok := found[row.ItemID]; ok {
			out = append(out, withWatchView(p, row.PriceCents, row.PriceType, row.DistanceM))
		}
	}
	return out, nil
}

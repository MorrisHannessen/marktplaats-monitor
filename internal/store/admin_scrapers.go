package store

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
)

// What a scraper is doing, on the admin page.
const (
	// It works, and is checking a watch or running a price check now.
	ScraperSearching = "searching"
	// It works, and waits for its next search.
	ScraperWorking = "working"
	// It works, but a search failed and it was told to wait.
	ScraperWaiting = "waiting"
	// It runs, but the scrapers before it keep every watch on time.
	ScraperStandby = "standby"
	// It stopped itself after a search was refused, until an admin resumes
	// it. It keeps its place meanwhile, so its share is not checked.
	ScraperStopped = "stopped"
	// Its heartbeat stopped: the container is down, or cannot reach Postgres.
	ScraperGone = "gone"
)

// AdminScraper is a scraper as the admin page shows it. Times are Unix
// milliseconds, 0 for none.
type AdminScraper struct {
	ID    string `json:"id"`
	State string `json:"state"`
	// Query is what it searches for now, when State is ScraperSearching.
	Query string `json:"query"`
	// Products is how many of the watches that are on are its share, at most
	// WatchesPerScraper. The scrapers take their work from one queue, so it is
	// how much of this scraper they fill, not which watches it checks.
	Products int `json:"products"`
	// NextRequestMS is when it may search again, when that is still to come.
	NextRequestMS int64 `json:"next_request_ms"`
	LastSeenMS    int64 `json:"last_seen_ms"`
	// Reason is a note (NoteText): why it stopped, or the search that failed.
	Reason string `json:"reason"`
}

// How far a search on the admin page is.
const (
	// A scraper is on it now.
	SearchNow = "now"
	// It goes first: a price check that waits, or a "check now".
	SearchQueued = "queued"
	// It is due at NextMS.
	SearchDue = "due"
	// The watch is switched off, or its account is blocked.
	SearchPaused = "paused"
)

// AdminSearch is something the scrapers search for: a watch that isn't
// archived, or a price check that waits or runs.
type AdminSearch struct {
	Query      string `json:"query"`
	Email      string `json:"email"`
	PriceCheck bool   `json:"price_check"`
	State      string `json:"state"`
	// Scraper is the one that is on it, when State is SearchNow.
	Scraper string `json:"scraper"`
	NextMS  int64  `json:"next_ms"`
}

// AdminSearchRows is how many watches the admin page lists at most.
const AdminSearchRows = 100

// AdminScrapersView is the admin page for the scrapers.
type AdminScrapersView struct {
	Scrapers []AdminScraper `json:"scrapers"`
	// Working is how many scrapers work now; the others stand by, are stopped
	// or are gone.
	Working int `json:"working"`
	// Products is how many watches are switched on, Capacity how many the
	// scrapers that run keep on time, PerScraper how many one of them does.
	Products   int `json:"products"`
	Capacity   int `json:"capacity"`
	PerScraper int `json:"per_scraper"`
	// CheckSeconds is how often a watch is checked now: IntervalSeconds, or
	// longer with more watches than the scrapers that work keep on time. 0
	// when no scraper works.
	CheckSeconds    int `json:"check_seconds"`
	IntervalSeconds int `json:"interval_seconds"`
	// SearchesDay is how many searches the scrapers made in the last 24
	// hours, -1 when the search log could not be read.
	SearchesDay int64         `json:"searches_day"`
	Searches    []AdminSearch `json:"searches"`
	// MoreSearches is how many watches Searches leaves out.
	MoreSearches int `json:"more_searches"`
}

// AdminScrapers returns the admin page for the scrapers.
func (s *Store) AdminScrapers(ctx context.Context, now time.Time) (AdminScrapersView, error) {
	out := AdminScrapersView{Scrapers: []AdminScraper{}, Searches: []AdminSearch{}, PerScraper: WatchesPerScraper, IntervalSeconds: config.CheckEverySeconds}
	duty, err := s.Queries.ScraperDuty(ctx)
	if err != nil {
		return out, err
	}
	rows, err := s.Queries.AdminScrapers(ctx, db.AdminScrapersParams{Now: now, RunningSince: now.Add(-PriceCheckRunTimeout)})
	if err != nil {
		return out, err
	}
	// The scrapers that have the work; a stopped one among them does none.
	places := onDuty(duty.Running, int(duty.Watches))
	out.Products, out.Capacity = int(duty.Watches), len(duty.Running)*WatchesPerScraper
	for _, row := range rows {
		scraper := AdminScraper{ID: row.ID, LastSeenMS: unixMS(row.LastHeartbeat)}
		place := slices.Index(places, row.ID)
		if place >= 0 {
			scraper.Products = min(WatchesPerScraper, max(0, out.Products-place*WatchesPerScraper))
			if row.BlockedReason == "" {
				out.Working++
			}
		}
		if row.NextRequestAt != nil && row.NextRequestAt.After(now) {
			scraper.NextRequestMS = row.NextRequestAt.UnixMilli()
		}
		switch {
		case !row.Alive:
			scraper.State, scraper.NextRequestMS = ScraperGone, 0
		case row.BlockedReason != "":
			scraper.State, scraper.Reason, scraper.NextRequestMS = ScraperStopped, row.BlockedReason, 0
		case row.Searching != "":
			scraper.State, scraper.Query = ScraperSearching, row.Searching
		case place < 0:
			scraper.State, scraper.NextRequestMS = ScraperStandby, 0
		case row.Failures > 0 && scraper.NextRequestMS != 0:
			scraper.State, scraper.Reason = ScraperWaiting, row.LastError
		default:
			scraper.State = ScraperWorking
		}
		out.Scrapers = append(out.Scrapers, scraper)
	}
	if out.Working > 0 {
		gap := int(SharedRequestGap / time.Second)
		out.CheckSeconds = max(config.CheckEverySeconds, (out.Products*gap+out.Working-1)/out.Working)
	}
	// The page is for when something is wrong, so it shows the rest without
	// the search log.
	if out.SearchesDay, err = s.Mongo.SearchesSince(ctx, now.Add(-24*time.Hour)); err != nil {
		slog.WarnContext(ctx, "admin scrapers page: count searches", "error", err)
		out.SearchesDay = -1
	}
	jobs, err := s.Queries.AdminOpenSearchJobs(ctx, db.AdminOpenSearchJobsParams{
		RunningSince: now.Add(-PriceCheckRunTimeout), PendingSince: now.Add(-PriceCheckClaimWindow),
	})
	if err != nil {
		return out, err
	}
	for _, job := range jobs {
		search := AdminSearch{Query: job.Query, Email: job.Email, PriceCheck: true, State: SearchQueued}
		if job.Running {
			search.State, search.Scraper = SearchNow, job.ScraperID
		}
		out.Searches = append(out.Searches, search)
	}
	watches, err := s.Queries.AdminWatchSearches(ctx, db.AdminWatchSearchesParams{Now: now, MaxRows: AdminSearchRows})
	if err != nil {
		return out, err
	}
	for _, watch := range watches {
		search := AdminSearch{Query: watch.Query, Email: watch.Email}
		switch {
		case watch.CheckingBy != "":
			search.State, search.Scraper = SearchNow, watch.CheckingBy
		case watch.Requested:
			search.State = SearchQueued
		case watch.Active:
			search.State, search.NextMS = SearchDue, watch.NextPollAt.UnixMilli()
		default:
			search.State = SearchPaused
		}
		out.Searches = append(out.Searches, search)
		out.MoreSearches = int(watch.Total) - len(watches)
	}
	// Both lists come in this order already. Together: what runs, what goes
	// first, what is due, what is paused.
	rank := map[string]int{SearchNow: 0, SearchQueued: 1, SearchDue: 2, SearchPaused: 3}
	slices.SortStableFunc(out.Searches, func(a, b AdminSearch) int { return rank[a.State] - rank[b.State] })
	return out, nil
}

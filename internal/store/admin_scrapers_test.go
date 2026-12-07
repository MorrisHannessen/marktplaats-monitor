package store

import (
	"errors"
	"slices"
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/testkit"
)

func TestScrapersWorkInOrderAsManyAsTheWatchesNeed(t *testing.T) {
	three := []string{"scraper-1", "scraper-2", "scraper-3"}
	for _, test := range []struct {
		watches int
		ready   []string
		want    int
	}{
		{0, three, 1}, // price checks and "check now" still need one
		{1, three, 1},
		{WatchesPerScraper, three, 1},
		{WatchesPerScraper + 1, three, 2},
		{2 * WatchesPerScraper, three, 2},
		{2*WatchesPerScraper + 1, three, 3},
		{10 * WatchesPerScraper, three, 3}, // more than they keep on time: all work
		{1, nil, 0},
	} {
		if got := onDuty(test.ready, test.watches); !slices.Equal(got, test.ready[:test.want]) {
			t.Errorf("%d watches, %v ready: %v work", test.watches, test.ready, got)
		}
	}
}

// otherScraper registers another scraper on the store's databases.
func otherScraper(t *testing.T, s *Store, id string) *Store {
	t.Helper()
	other, err := OpenStore(t.Context(), s.DB, s.Mongo, id, s.Keys)
	if err != nil {
		t.Fatal(err)
	}
	return other
}

// watchFor creates a watch of the test admin that searches for query.
func watchFor(t *testing.T, s *Store, query string, enabled bool) *Store {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.Search.Discovery, cfg.Search.Query, cfg.Monitor.Enabled = "manual", query, enabled
	return newWatch(t, s, cfg)
}

// A second scraper takes nothing while the first keeps every watch on time,
// and starts when there are more watches than that, or when the first goes
// away. A first one that stopped itself, or waits after a failed search, keeps
// its place: the second would only repeat the refused request.
func TestStandbyScraperWorksOnlyWhenNeeded(t *testing.T) {
	first := testStore(t)
	second := otherScraper(t, first, DefaultScraperID+"-2")
	now := time.Now()
	ctx := t.Context()
	for range WatchesPerScraper {
		watchFor(t, first, "ps5", true)
	}
	standsBy := func(when string) {
		t.Helper()
		if claim, err := second.ClaimWatch(ctx, now, ClaimOptions{}); !errors.Is(err, ErrNotDue) {
			t.Fatalf("%s: the second scraper took watch %q (%v)", when, claim.ID, err)
		}
	}
	works := func(when string) {
		t.Helper()
		claim, err := second.ClaimWatch(ctx, now, ClaimOptions{})
		if err != nil || claim.ID == "" {
			t.Fatalf("%s: the second scraper took nothing: %v", when, err)
		}
		if err := second.ForWatch(claim.ID).FinishWatch(ctx, claim); err != nil {
			t.Fatal(err)
		}
		now = now.Add(SharedRequestGap)
	}
	standsBy("as many watches as one scraper keeps on time")

	// A price check is the first scraper's too.
	if _, err := first.StartPriceCheck(ctx, testkit.Admin(t, first.DB), "Mac mini", now); err != nil {
		t.Fatal(err)
	}
	if job, err := second.ClaimPriceCheck(ctx, now); !errors.Is(err, ErrNotDue) {
		t.Fatalf("the second scraper took price check %q (%v)", job.ID, err)
	}
	if job, err := first.ClaimPriceCheck(ctx, now); err != nil || job.Query != "Mac mini" {
		t.Fatalf("the first scraper did not take the price check: %+v %v", job, err)
	}

	// Standing by did not use up its request slot: it starts at once.
	extra := watchFor(t, first, "bicycle", true)
	works("one watch more than one scraper keeps on time")
	execSQL(t, first, `UPDATE watches SET enabled = false WHERE id = $1`, extra.WatchID)
	standsBy("that watch paused again")

	// The once command checks its watch whichever scraper runs it.
	if claim, err := second.ClaimWatch(ctx, now, ClaimOptions{Only: extra.WatchID}); err != nil || claim.ID != extra.WatchID {
		t.Fatalf("once as a scraper that stands by: %+v %v", claim, err)
	}
	now = now.Add(SharedRequestGap)

	// The watches see the scraper that has the work, not the one standing by:
	// searching shows as stopped, and as waiting until the first may search.
	if err := first.Failure("refused", true, time.Time{}); err != nil {
		t.Fatal(err)
	}
	standsBy("the first scraper stopped")
	if st, err := second.SharedStatus(); err != nil || st.BlockedReason != "refused" {
		t.Fatalf("status with the working scraper stopped: %+v %v", st, err)
	}
	if err := first.Resume(); err != nil {
		t.Fatal(err)
	}
	wait := now.Add(30 * time.Minute).Truncate(time.Millisecond)
	if err := first.Failure("try later", false, wait); err != nil {
		t.Fatal(err)
	}
	standsBy("the first scraper waits after a failed search")
	if st, err := second.SharedStatus(); err != nil || st.BlockedReason != "" || st.NextRequestMS != wait.UnixMilli() || st.LastError != "try later" {
		t.Fatalf("status with the working scraper waiting: %+v %v, want the next search at %d", st, err, wait.UnixMilli())
	}

	// Both search from the server's own address, so the second waits too:
	// it would get the same answer. It takes over when the first goes away,
	// once the wait is over.
	execSQL(t, first, `UPDATE scrapers SET last_heartbeat = now() - interval '3 minutes' WHERE id = $1`, first.ScraperID)
	if claim, err := second.ClaimWatch(ctx, now, ClaimOptions{}); !errors.Is(err, ErrNotDue) {
		t.Fatalf("the second scraper took watch %q during the first one's wait (%v)", claim.ID, err)
	}
	now = wait
	works("the first scraper went away")
}

// A refusal or a wait holds for every scraper that searches from the same
// address, and for no other.
func TestScrapersShareRefusalsByAddress(t *testing.T) {
	a := testStore(t)
	b, c := otherScraper(t, a, "b"), otherScraper(t, a, "c")
	ctx := t.Context()
	for _, s := range []*Store{a, b} {
		if err := s.SetEgress(ctx, "direct"); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.SetEgress(ctx, "http://proxy.example:8080"); err != nil {
		t.Fatal(err)
	}
	stateOf := func(id string) (blocked string, next *time.Time) {
		t.Helper()
		if err := a.DB.QueryRow(ctx, `SELECT blocked_reason, next_request_at FROM scrapers WHERE id = $1`, id).Scan(&blocked, &next); err != nil {
			t.Fatal(err)
		}
		return blocked, next
	}
	now := time.Now().Truncate(time.Millisecond)
	long, short := now.Add(30*time.Minute), now.Add(5*time.Minute)
	if err := a.Failure("try later", false, long); err != nil {
		t.Fatal(err)
	}
	if _, next := stateOf(b.ScraperID); next == nil || !next.Equal(long) {
		t.Fatalf("same address: %v, want a wait until %v", next, long)
	}
	if _, next := stateOf(c.ScraperID); next != nil {
		t.Fatalf("another address waits too: %v", next)
	}
	// A shorter wait later does not cut the longer one short.
	if err := b.Failure("try later", false, short); err != nil {
		t.Fatal(err)
	}
	if _, next := stateOf(a.ScraperID); !next.Equal(long) {
		t.Fatalf("the longer wait was cut short: %v", next)
	}
	if err := b.Failure("refused", true, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if blocked, _ := stateOf(a.ScraperID); blocked != "refused" {
		t.Fatalf("same address not stopped: %q", blocked)
	}
	if blocked, _ := stateOf(c.ScraperID); blocked != "" {
		t.Fatalf("another address stopped: %q", blocked)
	}
}

func TestAdminScrapersView(t *testing.T) {
	first := testStore(t)
	second := otherScraper(t, first, DefaultScraperID+"-2")
	stopped := otherScraper(t, first, DefaultScraperID+"-3")
	otherScraper(t, first, DefaultScraperID+"-4")
	otherScraper(t, first, "old")
	now := time.Now()
	ctx := t.Context()
	// Each through a proxy of its own: a stop or a wait stays with its scraper.
	execSQL(t, first, `UPDATE scrapers SET egress = 'http://' || id`)
	if err := stopped.Failure("refused", true, time.Time{}); err != nil {
		t.Fatal(err)
	}
	execSQL(t, first, `UPDATE scrapers SET last_heartbeat = now() - interval '1 hour' WHERE id = $1`, DefaultScraperID+"-4")
	execSQL(t, first, `UPDATE scrapers SET last_heartbeat = now() - interval '8 days' WHERE id = 'old'`)

	// Seven watches that are on, so the first scraper is full and the second
	// has two; one paused watch does not count.
	for range WatchesPerScraper + 1 {
		watchFor(t, first, "ps5", true)
	}
	execSQL(t, first, `UPDATE watches SET next_poll_at = now() + interval '1 hour'`)
	checking := watchFor(t, first, "bicycle", true)
	watchFor(t, first, "paused", false)
	if claim, err := first.ClaimWatch(ctx, now, ClaimOptions{}); err != nil || claim.ID != checking.WatchID {
		t.Fatalf("claim: %+v %v", claim, err)
	}
	admin := testkit.Admin(t, first.DB)
	if _, err := first.StartPriceCheck(ctx, admin, "Mac mini", now); err != nil {
		t.Fatal(err)
	}
	// The second scraper waits after a failed search.
	if err := second.Failure("try later", false, now.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := checking.LogSearch(ctx, config.DefaultConfig().Search, marktplaats.SearchResult{}, now); err != nil {
		t.Fatal(err)
	}

	view, err := first.AdminScrapers(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if view.Working != 2 || view.Products != WatchesPerScraper+2 || view.Capacity != 3*WatchesPerScraper || view.PerScraper != WatchesPerScraper ||
		view.CheckSeconds != config.CheckEverySeconds || view.IntervalSeconds != config.CheckEverySeconds || view.SearchesDay != 1 {
		t.Fatalf("figures: %+v", view)
	}
	type want struct {
		id, state, query, reason string
		products                 int
	}
	wants := []want{
		{DefaultScraperID, ScraperSearching, "bicycle", "", WatchesPerScraper},
		{DefaultScraperID + "-2", ScraperWaiting, "", "try later", 2},
		{DefaultScraperID + "-3", ScraperStopped, "", "refused", 0},
		{DefaultScraperID + "-4", ScraperGone, "", "", 0},
	}
	if len(view.Scrapers) != len(wants) {
		t.Fatalf("scrapers: %+v", view.Scrapers)
	}
	for i, w := range wants {
		got := view.Scrapers[i]
		if got.ID != w.id || got.State != w.state || got.Query != w.query || got.Reason != w.reason || got.Products != w.products || got.LastSeenMS == 0 {
			t.Errorf("scraper %d: %+v, want %+v", i, got, w)
		}
	}
	if view.Scrapers[1].NextRequestMS != now.Add(10*time.Minute).UnixMilli() {
		t.Errorf("the waiting scraper's next search: %+v", view.Scrapers[1])
	}

	// The watch being checked, the price check that waits, the watches that
	// are due, the paused one.
	if len(view.Searches) != WatchesPerScraper+4 || view.MoreSearches != 0 {
		t.Fatalf("searches: %d, %d more: %+v", len(view.Searches), view.MoreSearches, view.Searches)
	}
	email := view.Searches[0].Email
	if now := view.Searches[0]; now.Query != "bicycle" || now.State != SearchNow || now.Scraper != DefaultScraperID || now.PriceCheck || email == "" {
		t.Errorf("first search: %+v", now)
	}
	if queued := view.Searches[1]; queued.Query != "Mac mini" || queued.State != SearchQueued || !queued.PriceCheck || queued.Email != email {
		t.Errorf("second search: %+v", queued)
	}
	if due := view.Searches[2]; due.Query != "ps5" || due.State != SearchDue || due.NextMS <= now.UnixMilli() {
		t.Errorf("third search: %+v", due)
	}
	if paused := view.Searches[len(view.Searches)-1]; paused.Query != "paused" || paused.State != SearchPaused {
		t.Errorf("last search: %+v", paused)
	}

	// With more watches than the running scrapers keep on time, every one of
	// them is full, the stopped one too, and the two that work come late.
	for range 2 * WatchesPerScraper {
		watchFor(t, first, "more", true)
	}
	if view, err = first.AdminScrapers(ctx, now); err != nil {
		t.Fatal(err)
	}
	products := 3*WatchesPerScraper + 2
	late := (products*int(SharedRequestGap/time.Second) + 1) / 2
	if view.Working != 2 || view.Products != products || view.Capacity != 3*WatchesPerScraper || view.CheckSeconds != late ||
		view.Scrapers[0].Products != WatchesPerScraper || view.Scrapers[1].Products != WatchesPerScraper ||
		view.Scrapers[2].State != ScraperStopped || view.Scrapers[2].Products != WatchesPerScraper {
		t.Fatalf("over capacity: %+v", view)
	}

	// Every scraper stopped: nothing is checked.
	execSQL(t, first, `UPDATE scrapers SET blocked_reason = 'refused'`)
	if view, err = first.AdminScrapers(ctx, now); err != nil || view.Working != 0 || view.CheckSeconds != 0 {
		t.Fatalf("all stopped: %+v %v", view, err)
	}
}

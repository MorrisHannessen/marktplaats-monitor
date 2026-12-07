package web

import (
	"log/slog"
	"sync"
	"time"

	"marktplaats-monitor/internal/clientfetch"
)

// Fetching a client's metadata document is a request from our server to an
// address someone else chose, from the IP the scrapers share. So it is limited
// (#104): per account and for everyone together, and a URL whose fetch failed
// isn't fetched again for a while. The documents of the real apps come from
// the database for a day after their first fetch, so they rarely count.
const (
	clientFetchesPerAccount = 10
	clientFetchesTotal      = 100
	clientFetchWindow       = time.Hour
	clientFetchFailedFor    = 10 * time.Minute
	// At most this many failed URLs are remembered; the oldest go first.
	clientFetchFailedMax = 10_000
	// The total stays at 100 until the refusals on /metrics
	// (mm_oauth_client_fetches_refused_total) show real apps waiting (#121).
)

// clientFetches counts the fetches of this web copy. Copies don't share it, so
// the limits are per copy, which is enough to keep the numbers small.
type clientFetches struct {
	mu      sync.Mutex
	total   []time.Time
	account map[string][]time.Time
	failed  map[string]time.Time
	// warned is when a full total was last logged.
	warned time.Time
	// now is the clock, read under mu so the times stay in order; tests
	// replace it.
	now func() time.Time
}

func newClientFetches() *clientFetches {
	return &clientFetches{account: map[string][]time.Time{}, failed: map[string]time.Time{}, now: time.Now}
}

// since keeps the times after start.
func since(times []time.Time, start time.Time) []time.Time {
	i := 0
	for i < len(times) && !times[i].After(start) {
		i++
	}
	return times[i:]
}

// freeIn is how long until one more of times fits under limit: until the
// oldest that has to go leaves the window. times are in order, all in it.
func freeIn(times []time.Time, limit int, now time.Time) time.Duration {
	if len(times) < limit {
		return 0
	}
	return times[len(times)-limit].Add(clientFetchWindow).Sub(now)
}

// allow reports whether account may fetch the document at url now, and counts
// the fetch when it may. A URL that failed a moment ago is refused without a
// fetch; so is any fetch past the account's or everyone's limit. A refusal
// says how long until the fetch would be allowed, the longest wait of the
// limits it hit, and which limits those were (clientfetch's reasons).
func (c *clientFetches) allow(account, url string) (time.Duration, []string, bool) {
	var warn time.Duration
	defer func() {
		// Logged outside the lock.
		if warn > 0 {
			slog.Warn("oauth client fetches: this web copy reached its hourly total", "total", clientFetchesTotal, "free_in", warn.Round(time.Second))
		}
	}()
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	var wait time.Duration
	var reasons []string
	refuse := func(reason string, in time.Duration) {
		reasons = append(reasons, reason)
		wait = max(wait, in)
	}
	if at, ok := c.failed[url]; ok {
		if in := at.Add(clientFetchFailedFor).Sub(now); in > 0 {
			refuse(clientfetch.Failed, in)
		} else {
			delete(c.failed, url)
		}
	}
	start := now.Add(-clientFetchWindow)
	c.total = since(c.total, start)
	// An account that went quiet is forgotten the next time the map is big.
	if len(c.account) > 1000 {
		for key, times := range c.account {
			if len(since(times, start)) == 0 {
				delete(c.account, key)
			}
		}
	}
	mine := since(c.account[account], start)
	if len(mine) == 0 {
		delete(c.account, account)
	}
	if in := freeIn(mine, clientFetchesPerAccount, now); in > 0 {
		refuse(clientfetch.Account, in)
	}
	if in := freeIn(c.total, clientFetchesTotal, now); in > 0 {
		refuse(clientfetch.Total, in)
		// The window rolls, so a full total is logged at most once an hour.
		if now.Sub(c.warned) >= clientFetchWindow {
			c.warned, warn = now, in
		}
	}
	if wait > 0 {
		return wait, reasons, false
	}
	c.total = append(c.total, now)
	c.account[account] = append(mine, now)
	return 0, nil, true
}

// fail remembers that the fetch of url failed now: its wait starts when the
// fetch has failed, not when it started.
func (c *clientFetches) fail(url string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if len(c.failed) >= clientFetchFailedMax {
		for key, at := range c.failed {
			if now.Sub(at) >= clientFetchFailedFor {
				delete(c.failed, key)
			}
		}
		// Still full: forget one at random rather than grow.
		for key := range c.failed {
			if len(c.failed) < clientFetchFailedMax {
				break
			}
			delete(c.failed, key)
		}
	}
	c.failed[url] = now
}

package web

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"marktplaats-monitor/internal/store"
)

// Light limits on heavy reads (#111), kept in each web copy: copies don't
// share them, so with two copies an account gets up to twice as much.
const (
	// Deal lists the cache doesn't hold, assessed for one account.
	assessesPerMinute = 30
	// Price histories read by one account.
	historiesPerMinute = 60
	// Requests to /mcp with a key or token of ours that doesn't exist, per
	// address (limitKeys): each costs a lookup.
	badMCPKeysPerMinute = 120
	// Requests to /mcp with a working key, per account, every request (tool
	// calls have their own limit as well).
	mcpRequestsPerMinute = 120
	// At most this many keys are remembered per limit; past it, the ones
	// whose window ended go, and then the oldest.
	windowKeysMax = 10_000
)

// window counts events per key in the last minute.
type window struct {
	mu     sync.Mutex
	events map[string][]time.Time
	// now is the clock; tests replace it.
	now func() time.Time
}

func newWindow() *window {
	return &window{events: map[string][]time.Time{}, now: time.Now}
}

// allow reports whether key may have one more event under limit a minute,
// and counts it when it may. A refusal says how long until one fits.
func (w *window) allow(key string, limit int) (time.Duration, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := w.now()
	times := since(w.events[key], now.Add(-time.Minute))
	if len(times) >= limit {
		w.events[key] = times
		return times[len(times)-limit].Add(time.Minute).Sub(now), false
	}
	if _, ok := w.events[key]; !ok && len(w.events) >= windowKeysMax {
		w.forget(now)
	}
	w.events[key] = append(times, now)
	return 0, true
}

// over reports whether key is at limit now, without counting.
func (w *window) over(key string, limit int) (time.Duration, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := w.now()
	times := since(w.events[key], now.Add(-time.Minute))
	if len(times) < limit {
		return 0, false
	}
	return times[len(times)-limit].Add(time.Minute).Sub(now), true
}

// forget drops the keys with nothing in the last minute, and if that isn't
// enough, the key whose last event is oldest. w.mu is held.
func (w *window) forget(now time.Time) {
	var oldest string
	var at time.Time
	for key, times := range w.events {
		if len(since(times, now.Add(-time.Minute))) == 0 {
			delete(w.events, key)
			continue
		}
		if last := times[len(times)-1]; oldest == "" || last.Before(at) {
			oldest, at = key, last
		}
	}
	if len(w.events) >= windowKeysMax {
		delete(w.events, oldest)
	}
}

// tooMany answers 429 with when to try again.
func tooMany(w http.ResponseWriter, r *http.Request, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int(wait.Seconds())+1)))
	apiError(w, r, http.StatusTooManyRequests, store.ErrTooManyReads)
}

// recent remembers keys for a while, such as the keys that worked lately.
type recent struct {
	mu  sync.Mutex
	at  map[string]time.Time
	ttl time.Duration
	now func() time.Time
}

func newRecent(ttl time.Duration) *recent {
	return &recent{at: map[string]time.Time{}, ttl: ttl, now: time.Now}
}

// add remembers key from now on. Past windowKeysMax keys, the expired ones
// go, and then the oldest.
func (r *recent) add(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if _, ok := r.at[key]; !ok && len(r.at) >= windowKeysMax {
		var oldest string
		var at time.Time
		for k, t := range r.at {
			if now.Sub(t) >= r.ttl {
				delete(r.at, k)
			} else if oldest == "" || t.Before(at) {
				oldest, at = k, t
			}
		}
		if len(r.at) >= windowKeysMax {
			delete(r.at, oldest)
		}
	}
	r.at[key] = now
}

// has reports whether key was added less than the ttl ago.
func (r *recent) has(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, ok := r.at[key]
	return ok && r.now().Sub(t) < r.ttl
}

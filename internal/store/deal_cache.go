package store

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/deals"
	"marktplaats-monitor/internal/i18n"
)

// DealCache keeps each watch's assessed deal list for a short while (#111),
// so paging through the deals, the dashboard's reloads and get_updates don't
// load and assess up to 5,000 listings again each time. It lives in one web
// copy. A finished check of the watch, or a change of its settings or of the
// deal rules, makes a new key, so nobody waits out the TTL for news.
type DealCache struct {
	// TTL is how long a list is used; MaxDeals how many deals all lists may
	// hold together. Zero takes the defaults.
	TTL      time.Duration
	MaxDeals int

	mu      sync.Mutex
	entries map[dealKey]*dealEntry
	total   int
}

const (
	dealCacheTTL      = 15 * time.Second
	dealCacheMaxDeals = 20000
)

// CacheDeals gives s, and the stores made from it after, a DealCache.
func (s *Store) CacheDeals() { s.DealCache = &DealCache{} }

// dealKey is what an assessed list depends on, besides the clock.
type dealKey struct {
	watch string
	// config is a hash of the watch's settings with the deal rules.
	config [32]byte
	lang   i18n.Lang
	// checked is the watch's last successful check, in Unix ms (0: none).
	checked int64
}

type dealEntry struct {
	// ready closes when the list is assessed; until then, others wait.
	ready chan struct{}
	// done is set, under the cache's lock, when list and err are.
	done      bool
	list      []deals.Deal
	truncated bool
	err       error
	// at is when the assessment started, which the list says; stored when
	// the list came, from which the TTL counts.
	at     time.Time
	stored time.Time
}

// ErrTooManyReads: the account assessed too many deal lists this minute
// (#111). A list already in the cache never gets it.
var ErrTooManyReads = i18n.E("web.too_many_reads")

type assessGateKey struct{}

// WithAssessGate returns ctx with gate, which Deals calls before it loads
// and assesses a list the cache doesn't hold: false refuses with
// ErrTooManyReads.
func WithAssessGate(ctx context.Context, gate func() bool) context.Context {
	return context.WithValue(ctx, assessGateKey{}, gate)
}

func gateAllows(ctx context.Context) bool {
	gate, _ := ctx.Value(assessGateKey{}).(func() bool)
	return gate == nil || gate()
}

func (c *DealCache) ttl() time.Duration {
	if c.TTL > 0 {
		return c.TTL
	}
	return dealCacheTTL
}

func (c *DealCache) maxDeals() int {
	if c.MaxDeals > 0 {
		return c.MaxDeals
	}
	return dealCacheMaxDeals
}

// get returns the list for key, assessed at most TTL before now, with the
// time it was assessed; or it calls load once for everyone who asks for key
// meanwhile. The list is shared: callers must not change its items (own).
func (c *DealCache) get(ctx context.Context, key dealKey, now time.Time, load func() ([]deals.Deal, bool, error)) ([]deals.Deal, bool, time.Time, error) {
	c.mu.Lock()
	if c.entries == nil {
		c.entries = map[dealKey]*dealEntry{}
	}
	if e, ok := c.entries[key]; ok {
		if !e.done {
			// Someone is assessing it now: wait for theirs.
			c.mu.Unlock()
			select {
			case <-e.ready:
			case <-ctx.Done():
				return nil, false, time.Time{}, ctx.Err()
			}
			return e.list, e.truncated, e.at, e.err
		}
		if now.Sub(e.stored) < c.ttl() {
			c.mu.Unlock()
			return e.list, e.truncated, e.at, nil
		}
		c.drop(key)
	}
	if !gateAllows(ctx) {
		c.mu.Unlock()
		return nil, false, time.Time{}, ErrTooManyReads
	}
	e := &dealEntry{ready: make(chan struct{}), at: now}
	c.entries[key] = e
	c.mu.Unlock()

	finished := false
	defer func() {
		if finished {
			return
		}
		// load panicked: the waiters get an error, and the next one loads.
		c.mu.Lock()
		e.err, e.done = errLoadPanicked, true
		if c.entries[key] == e {
			delete(c.entries, key)
		}
		c.mu.Unlock()
		close(e.ready)
	}()
	started := time.Now()
	list, truncated, err := load()
	finished = true
	c.mu.Lock()
	e.list, e.truncated, e.err, e.done = list, truncated, err, true
	// The caller's now, moved on by how long the load took.
	e.stored = now.Add(time.Since(started))
	if err != nil {
		c.drop(key)
	} else {
		c.total += weight(list)
		c.trim(key)
	}
	c.mu.Unlock()
	close(e.ready)
	return list, truncated, e.at, err
}

var errLoadPanicked = errors.New("assessing the deals failed")

// drop forgets key's entry. c.mu is held.
func (c *DealCache) drop(key dealKey) {
	e, ok := c.entries[key]
	if !ok {
		return
	}
	delete(c.entries, key)
	if e.done && e.err == nil {
		c.total -= weight(e.list)
	}
}

// weight is what a list counts for against MaxDeals: an empty one counts as
// one, so the number of lists is bounded too.
func weight(list []deals.Deal) int { return max(1, len(list)) }

// trim keeps one list per watch, the one just made (key), and then drops
// the oldest lists while they hold more than MaxDeals together. c.mu is held.
func (c *DealCache) trim(key dealKey) {
	for other, e := range c.entries {
		if other.watch == key.watch && other != key && e.done {
			c.drop(other)
		}
	}
	for c.total > c.maxDeals() {
		var oldest dealKey
		var at time.Time
		found := false
		for other, e := range c.entries {
			if e.done && other != key && (!found || e.at.Before(at)) {
				oldest, at, found = other, e.at, true
			}
		}
		if !found {
			return
		}
		c.drop(oldest)
	}
}

// configHash is the hash of what an assessment reads from cfg: its settings,
// and the deal rules, which its JSON leaves out.
func configHash(cfg config.Config) ([32]byte, error) {
	b, err := json.Marshal(struct {
		Config config.Config
		Rules  config.DealRules
	}{cfg, cfg.Rules})
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(b), nil
}

// own returns a copy of d that its caller may change: the cached list's
// items share their pointers.
func own(d deals.Deal) deals.Deal {
	if d.Bid != nil {
		bid := *d.Bid
		d.Bid = &bid
	}
	return d
}

package store

import (
	"context"
	"runtime"
	"sync/atomic"
	"time"

	"marktplaats-monitor/internal/i18n"
)

// A password hash is 600,000 rounds of PBKDF2: about 0.1 s on a fast PC and
// a few tenths of a second on the server's ARM cores. A flood of requests that
// each hash (sign-ins with a right password, sign-ups, resets) could take
// every core. So this process hashes at most HashSlots passwords at once, and
// leaves the other cores to everything else (#92). A request waits for a
// slot at most HashWait, with at most HashQueue requests waiting; past either,
// it gets ErrHashBusy, which the web app answers with 503 and Retry-After.
var (
	// HashSlots is half the cores, at least one: one on the server's two.
	HashSlots = max(1, runtime.NumCPU()/2)
	HashWait  = 5 * time.Second
	HashQueue = 32
)

// ErrHashBusy: too many password hashes wait already; try again in a moment.
var ErrHashBusy = i18n.E("web.hash_busy")

// hashLimiter hands out the slots. Its counters go to /metrics.
type hashLimiter struct {
	slots   chan struct{}
	waiting atomic.Int64
	waits   atomic.Int64 // requests that had to wait for a slot
	busy    atomic.Int64 // requests refused with ErrHashBusy
}

var hashes = &hashLimiter{slots: make(chan struct{}, HashSlots)}

// SetHashLimits replaces the limits; for tests.
func SetHashLimits(slots int, wait time.Duration, queue int) {
	HashSlots, HashWait, HashQueue = slots, wait, queue
	hashes = &hashLimiter{slots: make(chan struct{}, slots)}
}

// AcquireHash takes a slot for the password hashes of one request, waiting up
// to HashWait. Call release when the hashing is done.
func AcquireHash(ctx context.Context) (release func(), err error) {
	l := hashes
	free := func() { <-l.slots }
	select {
	case l.slots <- struct{}{}:
		return free, nil
	default:
	}
	if l.waiting.Add(1) > int64(HashQueue) {
		l.waiting.Add(-1)
		l.busy.Add(1)
		return nil, ErrHashBusy
	}
	defer l.waiting.Add(-1)
	l.waits.Add(1)
	timer := time.NewTimer(HashWait)
	defer timer.Stop()
	select {
	case l.slots <- struct{}{}:
		return free, nil
	case <-timer.C:
		l.busy.Add(1)
		return nil, ErrHashBusy
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// HashStats are the limiter's counters since the process started, and how
// many requests wait now.
type HashStats struct {
	Waits, Busy, Waiting int64
}

// CurrentHashStats returns the limiter's counters.
func CurrentHashStats() HashStats {
	l := hashes
	return HashStats{Waits: l.waits.Load(), Busy: l.busy.Load(), Waiting: l.waiting.Load()}
}

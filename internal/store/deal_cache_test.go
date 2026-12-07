package store

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/deals"
)

func listOf(n int) []deals.Deal { return make([]deals.Deal, n) }

func TestDealCacheUsesAListUntilItsTTL(t *testing.T) {
	c := &DealCache{TTL: time.Second}
	now := time.Unix(1000, 0)
	key := dealKey{watch: "a", checked: 1}
	loads := 0
	load := func() ([]deals.Deal, bool, error) { loads++; return listOf(3), false, nil }
	ctx := context.Background()
	for _, at := range []time.Duration{0, 500 * time.Millisecond, 999 * time.Millisecond} {
		if _, _, got, err := c.get(ctx, key, now.Add(at), load); err != nil || !got.Equal(now) {
			t.Fatalf("at %v: assessed %v (%v), want %v", at, got, err, now)
		}
	}
	if loads != 1 {
		t.Fatalf("%d loads inside the TTL, want 1", loads)
	}
	// The TTL counts from when the list was stored, a moment after now.
	c.get(ctx, key, now.Add(time.Second+time.Millisecond), load)
	if loads != 2 {
		t.Fatalf("%d loads after the TTL, want 2", loads)
	}
	// A new check of the watch is a new key: no waiting out the TTL.
	c.get(ctx, dealKey{watch: "a", checked: 2}, now.Add(time.Second+time.Millisecond), load)
	if loads != 3 || len(c.entries) != 1 || c.total != 3 {
		t.Fatalf("%d loads, %d lists, %d deals; want 3, one list per watch, 3", loads, len(c.entries), c.total)
	}
}

func TestDealCacheLoadsOnceForEveryoneWaiting(t *testing.T) {
	c := &DealCache{}
	var loads atomic.Int32
	release := make(chan struct{})
	load := func() ([]deals.Deal, bool, error) { loads.Add(1); <-release; return listOf(1), false, nil }
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if list, _, _, err := c.get(context.Background(), dealKey{watch: "a"}, time.Unix(0, 0), load); err != nil || len(list) != 1 {
				t.Errorf("got %d deals (%v)", len(list), err)
			}
		})
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if n := loads.Load(); n != 1 {
		t.Fatalf("%d loads, want 1", n)
	}
}

func TestDealCacheForgetsAFailedLoad(t *testing.T) {
	c := &DealCache{}
	boom := errors.New("boom")
	if _, _, _, err := c.get(context.Background(), dealKey{watch: "a"}, time.Unix(0, 0), func() ([]deals.Deal, bool, error) { return nil, false, boom }); !errors.Is(err, boom) {
		t.Fatalf("err %v, want boom", err)
	}
	if len(c.entries) != 0 || c.total != 0 {
		t.Fatalf("a failed load is kept: %d lists, %d deals", len(c.entries), c.total)
	}
}

func TestDealCacheDropsTheOldestPastMaxDeals(t *testing.T) {
	c := &DealCache{MaxDeals: 10}
	ctx := context.Background()
	for i, w := range []string{"a", "b", "c"} {
		c.get(ctx, dealKey{watch: w}, time.Unix(int64(i), 0), func() ([]deals.Deal, bool, error) { return listOf(4), false, nil })
	}
	if _, ok := c.entries[dealKey{watch: "a"}]; ok || len(c.entries) != 2 || c.total != 8 {
		t.Fatalf("lists %v, %d deals; want b and c, 8", c.entries, c.total)
	}
	// One list bigger than the cap is still used by its reader.
	list, _, _, _ := c.get(ctx, dealKey{watch: "d"}, time.Unix(5, 0), func() ([]deals.Deal, bool, error) { return listOf(20), false, nil })
	if len(list) != 20 || len(c.entries) != 1 {
		t.Fatalf("%d deals, %d lists; want 20, only d", len(list), len(c.entries))
	}
}

func TestDealCacheGateOnlyStopsLoads(t *testing.T) {
	c := &DealCache{}
	key := dealKey{watch: "a"}
	load := func() ([]deals.Deal, bool, error) { return listOf(1), false, nil }
	closed := WithAssessGate(context.Background(), func() bool { return false })
	if _, _, _, err := c.get(closed, key, time.Unix(0, 0), load); !errors.Is(err, ErrTooManyReads) {
		t.Fatalf("a closed gate: %v, want ErrTooManyReads", err)
	}
	c.get(context.Background(), key, time.Unix(0, 0), load)
	if _, _, _, err := c.get(closed, key, time.Unix(1, 0), load); err != nil {
		t.Fatalf("a cached list behind a closed gate: %v", err)
	}
}

func TestOwnCopiesTheBid(t *testing.T) {
	d := deals.Deal{Bid: &deals.BidInfo{}}
	o := own(d)
	if o.Bid == d.Bid {
		t.Fatal("own shares the bid")
	}
}

func TestConfigHashHoldsTheRules(t *testing.T) {
	var cfg config.Config
	a, _ := configHash(cfg)
	cfg.Rules.BidFrom = !cfg.Rules.BidFrom
	if b, _ := configHash(cfg); a == b {
		t.Fatal("new deal rules keep the key")
	}
}

func TestDealCacheSurvivesAPanickingLoad(t *testing.T) {
	c := &DealCache{}
	key := dealKey{watch: "a"}
	func() {
		defer func() { _ = recover() }()
		c.get(context.Background(), key, time.Unix(0, 0), func() ([]deals.Deal, bool, error) { panic("boom") })
	}()
	if list, _, _, err := c.get(context.Background(), key, time.Unix(0, 0), func() ([]deals.Deal, bool, error) { return listOf(1), false, nil }); err != nil || len(list) != 1 {
		t.Fatalf("after a panic: %d deals (%v)", len(list), err)
	}
}

// A slow load is used for the whole TTL after it was stored.
func TestDealCacheTTLCountsFromTheStore(t *testing.T) {
	c := &DealCache{TTL: 50 * time.Millisecond}
	key := dealKey{watch: "a"}
	loads := 0
	start := time.Now()
	c.get(context.Background(), key, start, func() ([]deals.Deal, bool, error) {
		loads++
		time.Sleep(100 * time.Millisecond)
		return listOf(1), false, nil
	})
	_, _, at, _ := c.get(context.Background(), key, time.Now(), func() ([]deals.Deal, bool, error) { loads++; return listOf(1), false, nil })
	if loads != 1 || !at.Equal(start) {
		t.Fatalf("%d loads, assessed %v; want 1, from the start %v", loads, at, start)
	}
}

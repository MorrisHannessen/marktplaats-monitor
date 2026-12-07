package store

import (
	"errors"
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
)

func enabledConfig() config.Config {
	cfg := manualTestConfig()
	cfg.Monitor.Enabled = true
	return cfg
}

// claimOrder claims watches one by one, a request gap apart, and returns
// their IDs in the order the scraper took them.
func claimOrder(t *testing.T, s *Store, n int) []string {
	t.Helper()
	now := time.Now()
	var ids []string
	for range n {
		claim, err := s.ClaimWatch(t.Context(), now, ClaimOptions{})
		if err != nil {
			t.Fatalf("claim %d: %v", len(ids), err)
		}
		ids = append(ids, claim.ID)
		now = now.Add(SharedRequestGap + time.Second)
	}
	return ids
}

// A new watch joins the back of the line: it waits behind the watches that
// were due before it, so swapping a product doesn't jump the queue (#105).
func TestNewWatchWaitsBehindOverdueOnes(t *testing.T) {
	s := testStore(t)
	longest := newWatch(t, s, enabledConfig())
	execSQL(t, s, `UPDATE watches SET next_poll_at = now() - interval '10 minutes' WHERE id = $1`, longest.WatchID)
	shortest := newWatch(t, s, enabledConfig())
	execSQL(t, s, `UPDATE watches SET next_poll_at = now() - interval '1 minute' WHERE id = $1`, shortest.WatchID)
	fresh := newWatch(t, s, enabledConfig())
	got := claimOrder(t, s, 3)
	want := []string{longest.WatchID, shortest.WatchID, fresh.WatchID}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("claimed %v, want %v (the new watch last)", got, want)
		}
	}
}

// With nothing waiting, a new watch is checked at once, as before: its first
// search comes as soon as a scraper is free.
func TestNewWatchIsDueAtOnce(t *testing.T) {
	s := testStore(t)
	later := newWatch(t, s, enabledConfig())
	execSQL(t, s, `UPDATE watches SET next_poll_at = now() + interval '5 minutes' WHERE id = $1`, later.WatchID)
	fresh := newWatch(t, s, enabledConfig())
	if got := claimOrder(t, s, 1); got[0] != fresh.WatchID {
		t.Fatalf("claimed %s, want the new watch %s", got[0], fresh.WatchID)
	}
}

// A restored watch that was due long ago joins the back of the line when it
// is turned on again, as the app does it: archive, restore, then on (#105).
func TestRestoredWatchJoinsTheBackOfTheLine(t *testing.T) {
	s := testStore(t)
	back := newWatch(t, s, enabledConfig())
	execSQL(t, s, `UPDATE watches SET next_poll_at = 'epoch' WHERE id = $1`, back.WatchID)
	revision := func() int64 {
		t.Helper()
		var n int64
		if err := s.DB.QueryRow(t.Context(), `SELECT revision FROM watches WHERE id = $1`, back.WatchID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if err := back.ArchiveWatch(t.Context(), revision()); err != nil {
		t.Fatal(err)
	}
	if err := back.RestoreWatch(t.Context(), revision()); err != nil {
		t.Fatal(err)
	}
	waiting := newWatch(t, s, enabledConfig())
	execSQL(t, s, `UPDATE watches SET next_poll_at = now() - interval '5 minutes' WHERE id = $1`, waiting.WatchID)
	if _, err := back.SaveSettings(enabledConfig(), revision()); err != nil {
		t.Fatal(err)
	}
	if got := claimOrder(t, s, 2); got[0] != waiting.WatchID || got[1] != back.WatchID {
		t.Fatalf("claimed %v, want %s then the restored %s", got, waiting.WatchID, back.WatchID)
	}
}

// The line has one clock, the database's (#121): a scraper whose clock runs
// an hour ahead doesn't take a watch that is due in half a minute, and its
// claim's lease and next check are counted from the database's time.
func TestTheLineUsesTheDatabaseClock(t *testing.T) {
	s := testStore(t)
	soon := newWatch(t, s, enabledConfig())
	execSQL(t, s, `UPDATE watches SET next_poll_at = now() + interval '30 seconds' WHERE id = $1`, soon.WatchID)
	overdue := newWatch(t, s, enabledConfig())
	execSQL(t, s, `UPDATE watches SET next_poll_at = now() - interval '1 minute' WHERE id = $1`, overdue.WatchID)
	ahead := time.Now().Add(time.Hour)
	if due, err := s.WatchDue(t.Context()); err != nil || !due {
		t.Fatalf("due: %v %v", due, err)
	}
	claim, err := s.ClaimWatch(t.Context(), ahead, ClaimOptions{})
	if err != nil || claim.ID != overdue.WatchID {
		t.Fatalf("claim: %+v %v, want the overdue watch", claim, err)
	}
	if lease := time.Until(claim.LockedUntil); lease > WatchLease+time.Minute || lease < WatchLease-time.Minute {
		t.Errorf("lease ends in %v, want about %v from the database's time", lease, WatchLease)
	}
	var interval int
	var nextIn float64
	if err := s.DB.QueryRow(t.Context(), `SELECT interval_seconds, extract(epoch FROM next_poll_at - now()) FROM watches WHERE id = $1`, overdue.WatchID).Scan(&interval, &nextIn); err != nil {
		t.Fatal(err)
	}
	if d := nextIn - float64(interval); d > 60 || d < -60 {
		t.Errorf("next check in %.0fs, want about %ds from the database's time", nextIn, interval)
	}
	if _, err := s.ClaimWatch(t.Context(), ahead.Add(SharedRequestGap+time.Second), ClaimOptions{}); !errors.Is(err, ErrNotDue) {
		t.Fatalf("a scraper an hour ahead took a watch due in 30 seconds: %v", err)
	}
	if err := s.FinishWatch(t.Context(), claim); err != nil {
		t.Fatal(err)
	}
	// "Check now" reads the lease on the database's clock too: one that ran
	// out there is free, whatever a scraper's clock says.
	execSQL(t, s, `UPDATE watches SET locked_by = 'scraper-x', locked_until = now() - interval '1 second' WHERE id = $1`, soon.WatchID)
	if err := soon.RequestCheck(t.Context()); err != nil {
		t.Fatalf("check now after the lease ran out: %v", err)
	}
	var locked bool
	if err := s.DB.QueryRow(t.Context(), `SELECT locked_until IS NOT NULL FROM watches WHERE id = $1`, overdue.WatchID).Scan(&locked); err != nil || locked {
		t.Fatalf("the claim's lease didn't match on finish: locked %v %v", locked, err)
	}
}

// The claim is the lease Postgres returned: when this scraper's lease ran out
// and it claimed the watch again, the old claim can neither finish nor save
// over the new one (#121).
func TestAnExpiredClaimCantTouchTheNewOne(t *testing.T) {
	s := testStore(t)
	w := newWatch(t, s, enabledConfig())
	execSQL(t, s, `UPDATE watches SET next_poll_at = now() - interval '1 minute' WHERE id = $1`, w.WatchID)
	start := time.Now()
	s.Clock = func() time.Time { return start }
	old, err := s.ClaimWatch(t.Context(), start, ClaimOptions{Only: w.WatchID})
	if err != nil {
		t.Fatal(err)
	}
	later := start.Add(WatchLease + time.Hour)
	s.Clock = func() time.Time { return later }
	fresh, err := s.ClaimWatch(t.Context(), later, ClaimOptions{Only: w.WatchID})
	if err != nil {
		t.Fatal(err)
	}
	if !fresh.LockedUntil.After(old.LockedUntil) {
		t.Fatalf("leases: old %v, new %v", old.LockedUntil, fresh.LockedUntil)
	}
	if err := s.FinishWatch(t.Context(), old); err != nil {
		t.Fatal(err)
	}
	var until time.Time
	if err := s.DB.QueryRow(t.Context(), `SELECT locked_until FROM watches WHERE id = $1`, w.WatchID).Scan(&until); err != nil || !until.Equal(fresh.LockedUntil) {
		t.Fatalf("the old claim's finish touched the new lease: %v %v, want %v", until, err, fresh.LockedUntil)
	}
	if _, err := s.Queries.LockClaimedWatch(t.Context(), db.LockClaimedWatchParams{ID: w.WatchID, ScraperID: s.ScraperID, LockedUntil: old.LockedUntil}); err == nil {
		t.Fatal("the old claim could still save its results")
	}
	if _, err := s.Queries.LockClaimedWatch(t.Context(), db.LockClaimedWatchParams{ID: w.WatchID, ScraperID: s.ScraperID, LockedUntil: fresh.LockedUntil}); err != nil {
		t.Fatalf("the new claim can't save its results: %v", err)
	}
}

package store

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"
)

func restoreHashLimits(t *testing.T) {
	slots, wait, queue := HashSlots, HashWait, HashQueue
	t.Cleanup(func() { SetHashLimits(slots, wait, queue) })
}

// One slot: a second request waits for it, and gets it once it's freed.
func TestHashLimiterWaitsForASlot(t *testing.T) {
	restoreHashLimits(t)
	SetHashLimits(1, time.Second, 4)
	release, err := AcquireHash(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan error, 1)
	go func() {
		r, err := AcquireHash(context.Background())
		if err == nil {
			r()
		}
		got <- err
	}()
	time.Sleep(50 * time.Millisecond)
	release()
	if err := <-got; err != nil {
		t.Fatalf("the waiting request: %v", err)
	}
	if s := CurrentHashStats(); s.Waits != 1 || s.Busy != 0 || s.Waiting != 0 {
		t.Fatalf("stats %+v, want one wait", s)
	}
}

// Past the wait, or past the queue, ErrHashBusy, counted.
func TestHashLimiterAnswersBusy(t *testing.T) {
	restoreHashLimits(t)
	SetHashLimits(1, 30*time.Millisecond, 1)
	release, err := AcquireHash(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	waited := make(chan error, 1)
	go func() {
		_, err := AcquireHash(context.Background())
		waited <- err
	}()
	time.Sleep(10 * time.Millisecond)
	// The queue holds one, which waits now: the next is refused at once.
	if _, err := AcquireHash(context.Background()); !errors.Is(err, ErrHashBusy) {
		t.Fatalf("past the queue: %v", err)
	}
	if err := <-waited; !errors.Is(err, ErrHashBusy) {
		t.Fatalf("past the wait: %v", err)
	}
	if s := CurrentHashStats(); s.Busy != 2 {
		t.Fatalf("stats %+v, want two refused", s)
	}
}

// The default is half the cores, at least one.
func TestHashSlotsDefault(t *testing.T) {
	if want := max(1, runtime.NumCPU()/2); cap(hashes.slots) != HashSlots || HashSlots != want {
		t.Fatalf("%d slots (cap %d), want %d", HashSlots, cap(hashes.slots), want)
	}
}

package web

import (
	"fmt"
	"testing"
	"time"

	"marktplaats-monitor/internal/deals"
)

func TestWindowCountsOneMinute(t *testing.T) {
	w := newWindow()
	now := time.Unix(1000, 0)
	w.now = func() time.Time { return now }
	for i := range 3 {
		if _, ok := w.allow("a", 3); !ok {
			t.Fatalf("event %d refused", i)
		}
		now = now.Add(10 * time.Second)
	}
	wait, ok := w.allow("a", 3)
	if ok || wait != 30*time.Second {
		t.Fatalf("fourth: %v %v, want refused for 30s", wait, ok)
	}
	if _, over := w.over("a", 3); !over {
		t.Fatal("over says no at the limit")
	}
	if _, ok := w.allow("b", 3); !ok {
		t.Fatal("another key is refused")
	}
	now = now.Add(30 * time.Second)
	if _, ok := w.allow("a", 3); !ok {
		t.Fatal("refused after the first event left the window")
	}
}

func TestWindowKeepsAtMostWindowKeysMax(t *testing.T) {
	w := newWindow()
	now := time.Unix(1000, 0)
	w.now = func() time.Time { return now }
	for i := range windowKeysMax + 5 {
		now = now.Add(time.Millisecond)
		w.allow(fmt.Sprint(i), 10)
	}
	if len(w.events) > windowKeysMax {
		t.Fatalf("%d keys kept, want at most %d", len(w.events), windowKeysMax)
	}
	if _, ok := w.events["0"]; ok {
		t.Fatal("the oldest key is kept")
	}
}

func TestPageUpdatesKeepsGroupsWhole(t *testing.T) {
	at := func(ms ...int64) []update {
		var u []update
		for _, m := range ms {
			u = append(u, update{deal: deals.Deal{FirstSeenMS: m}})
		}
		return u
	}
	times := func(u []update) []int64 {
		var ms []int64
		for _, x := range u {
			ms = append(ms, x.deal.FirstSeenMS)
		}
		return ms
	}
	for _, tc := range []struct {
		found []int64
		want  []int64
		more  bool
	}{
		{[]int64{3, 1, 2}, []int64{1, 2, 3}, false},
		{[]int64{4, 1, 2, 3}, []int64{1, 2, 3}, true},
		{[]int64{1, 3, 3, 3, 4}, []int64{1, 3, 3, 3}, true},
		{[]int64{3, 3, 3, 3}, []int64{3, 3, 3, 3}, false},
	} {
		page, more := pageUpdates(at(tc.found...), 3)
		if fmt.Sprint(times(page)) != fmt.Sprint(tc.want) || more != tc.more {
			t.Errorf("%v: %v more %v, want %v more %v", tc.found, times(page), more, tc.want, tc.more)
		}
	}
}

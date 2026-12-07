package deals

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"
)

var testAmsterdam = func() *time.Location {
	location, err := time.LoadLocation("Europe/Amsterdam")
	if err != nil {
		panic(err)
	}
	return location
}()

// amsterdamTime is a wall clock time in Amsterdam, "2006-01-02 15:04".
func amsterdamTime(t *testing.T, value string) time.Time {
	t.Helper()
	at, err := time.ParseInLocation("2006-01-02 15:04", value, testAmsterdam)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

// centsOf is -1 for no price.
func centsOf(cents *int64) int64 {
	if cents == nil {
		return -1
	}
	return *cents
}

// checkDays compares the lowest price of the days in want; -1 is none.
func checkDays(t *testing.T, h History, want map[string]int64) {
	t.Helper()
	got := map[string]int64{}
	for _, d := range h.Days {
		got[d.Day] = centsOf(d.LowestCents)
	}
	for day, cents := range want {
		if have, ok := got[day]; !ok || have != cents {
			t.Errorf("%s: lowest %d (listed %v), want %d", day, have, ok, cents)
		}
	}
}

func event(kind, id string, at time.Time, cents int64, previous *int64) HistoryEvent {
	return HistoryEvent{Kind: kind, AtMS: at.UnixMilli(), PriceCents: cents, PreviousCents: previous, ItemID: id}
}

func checkEvents(t *testing.T, h History, want []HistoryEvent) {
	t.Helper()
	got := make([]HistoryEvent, 0, len(h.Events))
	for _, e := range h.Events {
		e.Title, e.City = "", ""
		got = append(got, e)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("events:\n%s\nwant:\n%s", describe(got), describe(want))
	}
}

func describe(events []HistoryEvent) string {
	lines := []string{}
	for _, e := range events {
		lines = append(lines, fmt.Sprintf("  %s %s %s %d (before %d)", time.UnixMilli(e.AtMS).In(testAmsterdam).Format("2006-01-02 15:04"), e.Kind, e.ItemID, e.PriceCents, centsOf(e.PreviousCents)))
	}
	return strings.Join(lines, "\n")
}

// Days are calendar days in Amsterdam: a sighting just after midnight there
// belongs to the new day, also around the 25-hour day on which summer time
// ends (Sunday 25 October 2026).
func TestPriceHistoryDaysAreAmsterdamDays(t *testing.T) {
	now := amsterdamTime(t, "2026-10-27 12:00")
	seen := func(id string, at time.Time, cents int64) HistoryListing {
		return HistoryListing{ItemID: id, FirstSeen: at, LastSeen: at, PriceCents: cents, Stale: true}
	}
	h := PriceHistory([]HistoryListing{
		seen("m1", time.Date(2026, 10, 12, 22, 30, 0, 0, time.UTC), 30000), // 00:30 on the 13th, summer time
		seen("m2", time.Date(2026, 10, 25, 22, 30, 0, 0, time.UTC), 31000), // 23:30 on the 25th, winter time
		seen("m3", time.Date(2026, 10, 25, 23, 30, 0, 0, time.UTC), 32000), // 00:30 on the 26th
	}, now, testAmsterdam, 30)
	if len(h.Days) != 30 || h.Days[0].Day != "2026-09-28" || h.Days[29].Day != "2026-10-27" {
		t.Fatalf("days %s..%s (%d), want 2026-09-28..2026-10-27 (30)", h.Days[0].Day, h.Days[len(h.Days)-1].Day, len(h.Days))
	}
	checkDays(t, h, map[string]int64{
		"2026-10-12": -1, "2026-10-13": 30000, "2026-10-14": -1,
		"2026-10-24": -1, "2026-10-25": 31000, "2026-10-26": 32000, "2026-10-27": -1,
	})
	if h.NowCents != nil {
		t.Errorf("now = %d, want none: every listing is stale", *h.NowCents)
	}
	if start := HistoryStart(now, testAmsterdam, 30); !start.Equal(time.Date(2026, 9, 27, 22, 0, 0, 0, time.UTC)) {
		t.Errorf("30 days start at %v, want midnight summer time on 28 September", start)
	}
	if start := HistoryStart(now, testAmsterdam, 90); start.Format(time.RFC3339) != "2026-07-30T00:00:00+02:00" {
		t.Errorf("90 days start at %v, want 2026-07-30 at midnight", start)
	}
}

// A day counts at the price in effect when it ended: a drop and a rise on
// the same day leave the risen price.
func TestPriceHistoryFollowsPriceChanges(t *testing.T) {
	now, first := amsterdamTime(t, "2026-11-11 12:00"), amsterdamTime(t, "2026-11-01 10:00")
	l := HistoryListing{
		ItemID: "m1", Title: "Mac mini M4 16GB", City: "Utrecht", FirstSeen: first, LastSeen: now, PriceCents: 34900, Saved: true,
		Prices: []PricePoint{
			{38900, first},
			{36900, amsterdamTime(t, "2026-11-04 09:00")},
			{39900, amsterdamTime(t, "2026-11-04 18:00")},
			{34900, amsterdamTime(t, "2026-11-08 15:00")},
		},
	}
	h := PriceHistory([]HistoryListing{l}, now, testAmsterdam, 30)
	checkDays(t, h, map[string]int64{
		"2026-10-31": -1, "2026-11-01": 38900, "2026-11-03": 38900, "2026-11-04": 39900,
		"2026-11-07": 39900, "2026-11-08": 34900, "2026-11-11": 34900,
	})
	// 34900 from the 8th to today: the first of those days.
	if centsOf(h.NowCents) != 34900 || h.Lowest == nil || *h.Lowest != (HistoryLowest{Cents: 34900, Day: "2026-11-08"}) {
		t.Errorf("now %d, lowest %+v; want 34900 and 34900 on 2026-11-08", centsOf(h.NowCents), h.Lowest)
	}
	checkEvents(t, h, []HistoryEvent{
		event("price_drop", "m1", amsterdamTime(t, "2026-11-08 15:00"), 34900, ptr(int64(39900))),
		event("price_drop", "m1", amsterdamTime(t, "2026-11-04 09:00"), 36900, ptr(int64(38900))),
		event("found", "m1", first, 38900, nil),
	})
	if e := h.Events[0]; e.Title != "Mac mini M4 16GB" || e.City != "Utrecht" {
		t.Errorf("event names %q in %q, want the listing's", e.Title, e.City)
	}
}

// A saved listing that is gone counts up to the day it was last seen. A
// listing without a price history counts at the price the watch saw, and
// before its first known price at that one.
func TestPriceHistoryGoneAndUnknownPrices(t *testing.T) {
	now := amsterdamTime(t, "2026-11-11 12:00")
	found, last := amsterdamTime(t, "2026-11-02 08:00"), amsterdamTime(t, "2026-11-05 20:00")
	listings := []HistoryListing{
		{ItemID: "gone", FirstSeen: found, LastSeen: last, PriceCents: 30000, Saved: true, Stale: true, Prices: []PricePoint{{32000, found}, {30000, last}}},
		{ItemID: "unknown", FirstSeen: amsterdamTime(t, "2026-11-03 12:00"), LastSeen: now, PriceCents: 45000},
		{ItemID: "capped", FirstSeen: amsterdamTime(t, "2026-11-01 12:00"), LastSeen: now, PriceCents: 41000, Prices: []PricePoint{{41000, amsterdamTime(t, "2026-11-04 12:00")}}},
	}
	h := PriceHistory(listings, now, testAmsterdam, 30)
	checkDays(t, h, map[string]int64{
		"2026-10-31": -1, "2026-11-01": 41000, "2026-11-02": 32000, "2026-11-04": 32000,
		"2026-11-05": 30000, "2026-11-06": 41000, "2026-11-11": 41000,
	})
	if centsOf(h.NowCents) != 41000 || h.Lowest == nil || *h.Lowest != (HistoryLowest{Cents: 30000, Day: "2026-11-05"}) {
		t.Errorf("now %d, lowest %+v; want 41000 and 30000 on 2026-11-05", centsOf(h.NowCents), h.Lowest)
	}
	// Gone and the drop seen at its last sighting: gone is the later step.
	checkEvents(t, h, []HistoryEvent{
		event("gone", "gone", last, 30000, nil),
		event("price_drop", "gone", last, 30000, ptr(int64(32000))),
		event("found", "gone", found, 32000, nil),
	})
}

// The price history of a listing is shared by every watch: what changed
// before this watch found the listing, or after it last saw it, is not
// this watch's.
func TestPriceHistoryOnlyWhatTheWatchSaw(t *testing.T) {
	now := amsterdamTime(t, "2026-11-11 12:00")
	found, last := amsterdamTime(t, "2026-11-03 12:00"), amsterdamTime(t, "2026-11-05 10:00")
	l := HistoryListing{
		ItemID: "m1", FirstSeen: found, LastSeen: last, PriceCents: 30000, Saved: true, Stale: true,
		Prices: []PricePoint{{35000, amsterdamTime(t, "2026-11-02 12:00")}, {30000, found}, {25000, amsterdamTime(t, "2026-11-05 15:00")}},
	}
	// Seen today, so the watch is still searching and m1 has really gone.
	other := HistoryListing{ItemID: "other", FirstSeen: now, LastSeen: now, PriceCents: 50000}
	h := PriceHistory([]HistoryListing{l, other}, now, testAmsterdam, 30)
	checkDays(t, h, map[string]int64{"2026-11-02": -1, "2026-11-03": 30000, "2026-11-05": 30000, "2026-11-06": -1})
	checkEvents(t, h, []HistoryEvent{
		event("gone", "m1", last, 30000, nil),
		event("found", "m1", found, 30000, nil),
	})
}

// A likely scam is never the lowest price, nor the current one, and has no
// event but its own.
func TestPriceHistoryLeavesOutLikelyScams(t *testing.T) {
	now := amsterdamTime(t, "2026-11-11 12:00")
	scamFound := amsterdamTime(t, "2026-11-01 09:00")
	listings := []HistoryListing{
		{ItemID: "scam", FirstSeen: scamFound, LastSeen: now, PriceCents: 9900, Saved: true, LikelyScam: true,
			Prices: []PricePoint{{19900, scamFound}, {9900, amsterdamTime(t, "2026-11-02 09:00")}}},
		{ItemID: "early", FirstSeen: amsterdamTime(t, "2026-11-03 09:00"), LastSeen: amsterdamTime(t, "2026-11-03 18:00"), PriceCents: 30000, Stale: true},
		{ItemID: "later", FirstSeen: amsterdamTime(t, "2026-11-04 09:00"), LastSeen: now, PriceCents: 30000, Saved: true,
			Prices: []PricePoint{{35000, amsterdamTime(t, "2026-11-04 09:00")}, {30000, amsterdamTime(t, "2026-11-09 09:00")}}},
	}
	h := PriceHistory(listings, now, testAmsterdam, 30)
	checkDays(t, h, map[string]int64{
		"2026-11-01": -1, "2026-11-02": -1, "2026-11-03": 30000, "2026-11-04": 35000, "2026-11-08": 35000, "2026-11-09": 30000, "2026-11-11": 30000,
	})
	// 30000 on the 3rd and again from the 9th: the 3rd.
	if centsOf(h.NowCents) != 30000 || h.Lowest == nil || *h.Lowest != (HistoryLowest{Cents: 30000, Day: "2026-11-03"}) {
		t.Errorf("now %d, lowest %+v; want 30000 and 30000 on 2026-11-03", centsOf(h.NowCents), h.Lowest)
	}
	checkEvents(t, h, []HistoryEvent{
		event("price_drop", "later", amsterdamTime(t, "2026-11-09 09:00"), 30000, ptr(int64(35000))),
		event("found", "later", amsterdamTime(t, "2026-11-04 09:00"), 35000, nil),
		event("scam_hidden", "scam", scamFound, 19900, nil),
	})
}

// The events are of saved listings, the ones the user would buy: an unsaved
// listing's drop is left out. And a saved listing is only gone when the watch
// went on seeing others after it: on a paused product every listing ends up
// stale at its last check, and none of them has gone.
func TestPriceHistoryEventsOfSavedListingsThatReallyWent(t *testing.T) {
	now := amsterdamTime(t, "2026-11-11 12:00")
	paused := amsterdamTime(t, "2026-11-09 18:00")
	listings := []HistoryListing{
		{ItemID: "a", FirstSeen: amsterdamTime(t, "2026-11-08 10:00"), LastSeen: paused, PriceCents: 30000, Saved: true, Stale: true},
		{ItemID: "b", FirstSeen: amsterdamTime(t, "2026-11-08 11:00"), LastSeen: paused.Add(-10 * time.Minute), PriceCents: 31000, Saved: true, Stale: true},
		{ItemID: "pricey", FirstSeen: amsterdamTime(t, "2026-11-08 12:00"), LastSeen: paused, PriceCents: 60000, Stale: true,
			Prices: []PricePoint{{65000, amsterdamTime(t, "2026-11-08 12:00")}, {60000, amsterdamTime(t, "2026-11-09 12:00")}}},
	}
	h := PriceHistory(listings, now, testAmsterdam, 30)
	checkEvents(t, h, []HistoryEvent{
		event("found", "b", amsterdamTime(t, "2026-11-08 11:00"), 31000, nil),
		event("found", "a", amsterdamTime(t, "2026-11-08 10:00"), 30000, nil),
	})
	// Once the watch searches again and sees a new listing, a and b are gone.
	listings = append(listings, HistoryListing{ItemID: "new", FirstSeen: now, LastSeen: now, PriceCents: 45000})
	h = PriceHistory(listings, now, testAmsterdam, 30)
	checkEvents(t, h, []HistoryEvent{
		event("gone", "a", paused, 30000, nil),
		event("gone", "b", paused.Add(-10*time.Minute), 31000, nil),
		event("found", "b", amsterdamTime(t, "2026-11-08 11:00"), 31000, nil),
		event("found", "a", amsterdamTime(t, "2026-11-08 10:00"), 30000, nil),
	})
}

// The events are the newest 8 in the window, newest first.
func TestPriceHistoryEvents(t *testing.T) {
	now := amsterdamTime(t, "2026-11-11 12:00")
	listings := []HistoryListing{{
		// Found and a first drop before the window (from 13 October): only
		// the drop in it counts.
		ItemID: "old", FirstSeen: amsterdamTime(t, "2026-10-01 12:00"), LastSeen: now, PriceCents: 30000, Saved: true,
		Prices: []PricePoint{{33000, amsterdamTime(t, "2026-10-01 12:00")}, {32000, amsterdamTime(t, "2026-10-10 12:00")}, {30000, amsterdamTime(t, "2026-11-10 12:00")}},
	}}
	for i := range 9 {
		at := amsterdamTime(t, "2026-11-01 12:00").Add(time.Duration(i) * time.Hour)
		listings = append(listings, HistoryListing{ItemID: fmt.Sprintf("m%d", i), FirstSeen: at, LastSeen: now, PriceCents: 40000, Saved: true})
	}
	h := PriceHistory(listings, now, testAmsterdam, 30)
	want := []HistoryEvent{event("price_drop", "old", amsterdamTime(t, "2026-11-10 12:00"), 30000, ptr(int64(32000)))}
	for i := 8; len(want) < 8; i-- {
		want = append(want, event("found", fmt.Sprintf("m%d", i), amsterdamTime(t, "2026-11-01 12:00").Add(time.Duration(i)*time.Hour), 40000, nil))
	}
	checkEvents(t, h, want)

	// The week line counts all of them: since 5 November, the drop only; since
	// 13 October, the drop and all nine finds.
	if got := RecentEvents(listings, HistoryStart(now, testAmsterdam, WeekDays), now); len(got) != 1 || got[0].Kind != "price_drop" {
		t.Fatalf("week: %+v, want the drop", got)
	}
	if got := RecentEvents(listings, HistoryStart(now, testAmsterdam, 30), now); len(got) != 10 {
		t.Fatalf("30 days: %d events, want all 10", len(got))
	}
}

// Without listings every day is empty, and the JSON says so with nulls and
// an empty list.
func TestPriceHistoryWithoutListings(t *testing.T) {
	h := PriceHistory(nil, amsterdamTime(t, "2026-11-11 12:00"), testAmsterdam, 90)
	if len(h.Days) != 90 || h.Days[0].Day != "2026-08-14" || h.Lowest != nil || h.NowCents != nil {
		t.Fatalf("history %+v, want 90 empty days from 2026-08-14", h)
	}
	for _, d := range h.Days {
		if d.LowestCents != nil {
			t.Fatalf("%s: lowest %d, want none", d.Day, *d.LowestCents)
		}
	}
	body, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{`{"days":[{"day":"2026-08-14","lowest_cents":null},`, `"now_cents":null,"lowest":null,"events":[]}`} {
		if !strings.Contains(string(body), part) {
			t.Errorf("JSON %s lacks %s", body, part)
		}
	}
}

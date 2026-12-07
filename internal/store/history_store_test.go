package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"marktplaats-monitor/internal/deals"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/scam"
)

// The price history charts what the overview picks from, saved or not and
// however long ago it was seen in the window, under the watch's current
// search settings.
func TestPriceHistoryChartsWhatTheOverviewPicksFrom(t *testing.T) {
	s := testStore(t)
	c, now := dealConfig(), time.Now()
	// The default shows reserved listings in the search; the chart leaves them
	// out anyway, like the overview.
	c.Search.IncludeReserved = true
	day := func(at time.Time) string { return at.In(amsterdam).Format(time.DateOnly) }
	old, older := now.Add(-20*24*time.Hour), now.Add(-40*24*time.Hour)
	mustRecord(t, s, []marktplaats.Product{dealProduct("m0", 10000)}, c, older)
	// Above the alert price, so never saved, and seen too long ago for the
	// deal list: still on the chart.
	mustRecord(t, s, []marktplaats.Product{dealProduct("m1", 30000)}, c, old)
	reserved, promoted, accessory, scam := dealProduct("m3", 12000), dealProduct("m4", 11000), dealProduct("m5", 5000), dealProduct("m6", 9000)
	reserved.Reserved, promoted.Promoted = true, true
	accessory.Title = "PS5 controller"
	scam.Description = "Betalen met een tikkie naar NL12ABCD0123456789"
	mustRecord(t, s, []marktplaats.Product{dealProduct("m2", 20000), reserved, promoted, accessory, scam}, c, now)

	history, err := s.PriceHistory(context.Background(), c, now, 30)
	if err != nil {
		t.Fatal(err)
	}
	if got := lowestOn(history, day(old)); got != 30000 {
		t.Errorf("%s: lowest %d, want 30000 from the unsaved listing", day(old), got)
	}
	if got := lowestOn(history, day(now)); got != 20000 || history.NowCents == nil || *history.NowCents != 20000 {
		t.Errorf("today: lowest %d, now %v; want 20000 without the reserved, promoted, accessory and scam listings", got, history.NowCents)
	}
	if got := eventNames(history); !slices.Equal(got, []string{"found m2", "scam_hidden m6"}) {
		t.Errorf("events %v, want m2 found and m6 hidden", got)
	}
	for _, e := range history.Events {
		if e.ItemID == "m6" && e.PriceCents != 9000 {
			t.Errorf("hidden scam at %d, want 9000", e.PriceCents)
		}
	}

	history, err = s.PriceHistory(context.Background(), c, now, 90)
	if err != nil {
		t.Fatal(err)
	}
	if got := lowestOn(history, day(older)); got != 10000 || history.Lowest == nil || *history.Lowest != (deals.HistoryLowest{Cents: 10000, Day: day(older)}) {
		t.Errorf("90 days: %s at %d, lowest %+v; want 10000 that day", day(older), got, history.Lowest)
	}
	if got := eventNames(history); !slices.Equal(got, []string{"found m2", "scam_hidden m6", "gone m0", "found m0"}) {
		t.Errorf("90 days: events %v, want m0 found and gone after today's", got)
	}

	// Other search settings have no history yet.
	c.Search.Query = "xbox series x"
	if history, err = s.PriceHistory(context.Background(), c, now, 30); err != nil || history.NowCents != nil || history.Lowest != nil || len(history.Events) != 0 {
		t.Fatalf("other settings: %+v, %v", history, err)
	}
}

// A saved listing is a likely scam by its checks, as on the dashboard, not
// only by its search data. And the price history in MongoDB keeps the price of
// every price type: the 0 of "Bieden" before a listing got a fixed price is
// no asking price.
func TestPriceHistoryReadsTheChecksAndOnlyAskingPrices(t *testing.T) {
	s := testStore(t)
	c, now := dealConfig(), time.Now()
	bidding := dealProduct("m3", 0)
	bidding.PriceType = "FAST_BID"
	mustRecord(t, s, []marktplaats.Product{bidding}, c, now.Add(-48*time.Hour))
	checked := dealProduct("m1", 20000)
	mustRecord(t, s, []marktplaats.Product{checked, dealProduct("m2", 22000), dealProduct("m3", 40000)}, c, now)
	ai := scam.AICheck{Percent: 80, Verdict: "likely_scam", Summary: "Odd", Reasons: []string{}, OddDetails: []string{}, Complete: true, Model: "test", CheckedMS: now.UnixMilli()}
	if err := s.SaveAICheck(context.Background(), checked, ai); err != nil {
		t.Fatal(err)
	}

	history, err := s.PriceHistory(context.Background(), c, now, 30)
	if err != nil {
		t.Fatal(err)
	}
	today := now.In(amsterdam).Format(time.DateOnly)
	if history.NowCents == nil || *history.NowCents != 22000 || history.Lowest == nil || *history.Lowest != (deals.HistoryLowest{Cents: 22000, Day: today}) {
		t.Errorf("today %d, lowest %+v; want 22000 now and lowest today, without the AI's likely scam or the bidding price", lowestOn(history, today), history.Lowest)
	}
	if got := eventNames(history); !slices.Equal(got, []string{"scam_hidden m1", "found m2"}) {
		t.Errorf("events %v, want m1 hidden and m2 found", got)
	}
}

func lowestOn(h deals.History, day string) int64 {
	for _, d := range h.Days {
		if d.Day == day && d.LowestCents != nil {
			return *d.LowestCents
		}
	}
	return -1
}

func eventNames(h deals.History) []string {
	names := []string{}
	for _, e := range h.Events {
		names = append(names, e.Kind+" "+e.ItemID)
	}
	return names
}

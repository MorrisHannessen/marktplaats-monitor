package deals

import (
	"cmp"
	"slices"
	"sort"
	"time"
)

// The price history of a product: the lowest asking price per calendar day and
// a short list of what changed. The app writes the texts from the kinds, in the
// reader's language.

// HistoryDays are the lengths a price history can have, in days, the default
// first. Listings are deleted 90 days after they were last seen
// (docs/LEGITIMATE-INTEREST.md), so it goes back no further.
var HistoryDays = []int{30, 90}

// maxHistoryEvents is how many changes a price history lists.
const maxHistoryEvents = 8

// PricePoint is a price and when it was first seen.
type PricePoint struct {
	Cents int64
	At    time.Time
}

// HistoryListing is a listing as PriceHistory reads it.
type HistoryListing struct {
	ItemID, Title, City string
	// When the watch first and last saw it under its search settings.
	FirstSeen, LastSeen time.Time
	// PriceCents is the price the watch last saw.
	PriceCents int64
	// Prices has an entry each time the price changed, oldest first. The
	// oldest changes may have been dropped (see products.PricePoint).
	Prices []PricePoint
	// Saved: once at the alert price or a good deal. Stale: not seen for
	// DealFreshness. LikelyScam: the scam checks say likely.
	Saved, Stale, LikelyScam bool
}

// History is the price history of a product.
type History struct {
	// Days ends with today.
	Days []HistoryDay `json:"days"`
	// NowCents is the lowest price of the listings that are current.
	NowCents *int64         `json:"now_cents"`
	Lowest   *HistoryLowest `json:"lowest"`
	// Events are newest first.
	Events []HistoryEvent `json:"events"`
}

type HistoryDay struct {
	Day         string `json:"day"` // YYYY-MM-DD
	LowestCents *int64 `json:"lowest_cents"`
}

// HistoryLowest is the lowest price of the days and the first day it was asked.
type HistoryLowest struct {
	Cents int64  `json:"cents"`
	Day   string `json:"day"`
}

// HistoryEvent is a change: found, price_drop, gone or scam_hidden. PriceCents
// is the price at AtMS; PreviousCents, of a price_drop only, the one before.
type HistoryEvent struct {
	Kind          string `json:"kind"`
	AtMS          int64  `json:"at_ms"`
	PriceCents    int64  `json:"price_cents"`
	PreviousCents *int64 `json:"previous_cents"`
	Title         string `json:"title"`
	City          string `json:"city"`
	ItemID        string `json:"item_id"`
}

// HistoryStart is when a price history of days, ending today, starts: midnight
// in loc.
func HistoryStart(now time.Time, loc *time.Location, days int) time.Time {
	y, m, d := now.In(loc).Date()
	return time.Date(y, m, d-days+1, 0, 0, 0, 0, loc)
}

// PriceHistory charts listings over the last days calendar days in loc. A
// listing counts on each day it was on the market, from its first to its last
// sighting, at the price in effect at the end of that day, or at its last
// sighting when that was earlier. A likely scam counts nowhere but in its own
// event.
func PriceHistory(listings []HistoryListing, now time.Time, loc *time.Location, days int) History {
	start := HistoryStart(now, loc, days)
	out := History{Days: make([]HistoryDay, 0, max(days, 0)), Events: []HistoryEvent{}}
	for i := range days {
		// AddDate keeps midnight on days of 23 or 25 hours.
		from, to := start.AddDate(0, 0, i), start.AddDate(0, 0, i+1)
		day := HistoryDay{Day: from.Format(time.DateOnly)}
		for _, l := range listings {
			if l.LikelyScam || !l.FirstSeen.Before(to) || l.LastSeen.Before(from) {
				continue
			}
			at := to.Add(-time.Nanosecond)
			if l.LastSeen.Before(at) {
				at = l.LastSeen
			}
			price := l.priceAt(at)
			if day.LowestCents == nil || price < *day.LowestCents {
				day.LowestCents = &price
			}
		}
		if day.LowestCents != nil && (out.Lowest == nil || *day.LowestCents < out.Lowest.Cents) {
			out.Lowest = &HistoryLowest{Cents: *day.LowestCents, Day: day.Day}
		}
		out.Days = append(out.Days, day)
	}
	for _, l := range listings {
		if !l.LikelyScam && !l.Stale && (out.NowCents == nil || l.PriceCents < *out.NowCents) {
			price := l.PriceCents
			out.NowCents = &price
		}
	}
	out.Events = historyEvents(listings, start, now, maxHistoryEvents)
	return out
}

// priceAt is the price in effect at t: the last change seen by then, the
// oldest known one before that, or PriceCents without a history.
func (l HistoryListing) priceAt(t time.Time) int64 {
	if len(l.Prices) == 0 {
		return l.PriceCents
	}
	next := sort.Search(len(l.Prices), func(i int) bool { return l.Prices[i].At.After(t) })
	return l.Prices[max(next-1, 0)].Cents
}

// WeekDays is how far back the dashboard's "Deze week" line looks: today and
// the six calendar days before it.
const WeekDays = 7

// RecentEvents lists every change between start and now, newest first, as
// PriceHistory does but without its limit: the dashboard's week line counts
// them across products.
func RecentEvents(listings []HistoryListing, start, now time.Time) []HistoryEvent {
	return historyEvents(listings, start, now, -1)
}

// historyEvents lists the changes between start and now, newest first, at
// most limit of them (all with a negative limit). At the
// same moment the later step of a listing goes first: gone, then a drop, then
// found. Like found, drops and gone are of saved listings only: the ones the
// user would buy.
func historyEvents(listings []HistoryListing, start, now time.Time, limit int) []HistoryEvent {
	events := []HistoryEvent{}
	// A listing is only gone when the watch went on seeing others after it:
	// on a paused product, or while the searches fail, every listing ends up
	// stale without having gone anywhere.
	var latest time.Time
	for _, l := range listings {
		if l.LastSeen.After(latest) {
			latest = l.LastSeen
		}
	}
	add := func(kind string, l HistoryListing, at time.Time, price int64, previous *int64) {
		if at.Before(start) || at.After(now) {
			return
		}
		events = append(events, HistoryEvent{Kind: kind, AtMS: at.UnixMilli(), PriceCents: price, PreviousCents: previous, Title: l.Title, City: l.City, ItemID: l.ItemID})
	}
	for _, l := range listings {
		if l.LikelyScam {
			add("scam_hidden", l, l.FirstSeen, l.priceAt(l.FirstSeen), nil)
			continue
		}
		if !l.Saved {
			continue
		}
		add("found", l, l.FirstSeen, l.priceAt(l.FirstSeen), nil)
		for i := 1; i < len(l.Prices); i++ {
			before, after := l.Prices[i-1], l.Prices[i]
			// The history is shared by every watch: only drops this watch
			// saw, after it found the listing and until it last saw it.
			if after.Cents < before.Cents && after.At.After(l.FirstSeen) && !after.At.After(l.LastSeen) {
				previous := before.Cents
				add("price_drop", l, after.At, after.Cents, &previous)
			}
		}
		if l.Stale && latest.Sub(l.LastSeen) > DealFreshness {
			add("gone", l, l.LastSeen, l.priceAt(l.LastSeen), nil)
		}
	}
	step := map[string]int{"found": 0, "scam_hidden": 0, "price_drop": 1, "gone": 2}
	slices.SortFunc(events, func(a, b HistoryEvent) int {
		return cmp.Or(cmp.Compare(b.AtMS, a.AtMS), cmp.Compare(step[b.Kind], step[a.Kind]), cmp.Compare(a.ItemID, b.ItemID))
	})
	if limit >= 0 && len(events) > limit {
		events = events[:limit]
	}
	return events
}

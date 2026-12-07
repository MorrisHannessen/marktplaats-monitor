package store

import (
	"context"
	"slices"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
)

// WatchesPerScraper is how many watches one scraper keeps on time: a watch is
// due every config.CheckEverySeconds, and a scraper searches once per
// SharedRequestGap.
const WatchesPerScraper = config.CheckEverySeconds / int(SharedRequestGap/time.Second)

// ScrapersNeeded is how many scrapers that many switched-on watches need: one
// for every WatchesPerScraper of them, and always one, for price checks and
// "check now".
func ScrapersNeeded(watches int) int {
	return max(1, (watches+WatchesPerScraper-1)/WatchesPerScraper)
}

// onDuty returns the scrapers that have the work, of the ones that run (in the
// order they get it): as many as the watches need, the first ones. The rest
// stand by. One of those takes a place when a scraper before it goes away (its
// heartbeat stops). A scraper that stopped itself, or waits after a failed
// search, keeps its place: without a proxy of its own the next scraper would
// send the same request from the same address, right after Marktplaats
// refused it. With more watches than the running scrapers keep on time, all
// of them work and the checks come late.
func onDuty(running []string, watches int) []string {
	return running[:min(len(running), ScrapersNeeded(watches))]
}

// onDuty reports whether this scraper is one of those that have the work now.
func (s *Store) onDuty(ctx context.Context, q *db.Queries) (bool, error) {
	duty, err := q.ScraperDuty(ctx)
	if err != nil {
		return false, err
	}
	return slices.Contains(onDuty(duty.Running, int(duty.Watches)), s.ScraperID), nil
}

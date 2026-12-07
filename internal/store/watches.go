package store

import (
	"context"
	"time"
)

// SharedStatus is what the scrapers that work (onDuty) together mean for the
// watches: when the next search can start at the earliest, and why searching
// stopped when every one of them is stopped or none runs. Scrapers that stand
// by, and ones without a heartbeat in the last ScraperAlive, do not count.
type SharedStatus struct {
	NextRequestMS int64  `json:"next_request_ms"`
	BlockedReason string `json:"blocked_reason"`
	LastError     string `json:"last_error"`
	GapSeconds    int    `json:"gap_seconds"`
	Failures      int    `json:"-"`
}

func (s *Store) SharedStatus() (SharedStatus, error) {
	st := SharedStatus{GapSeconds: int(SharedRequestGap / time.Second)}
	ctx := context.Background()
	duty, err := s.Queries.ScraperDuty(ctx)
	if err != nil {
		return st, err
	}
	row, err := s.Queries.SharedScraperStatus(ctx, onDuty(duty.Running, int(duty.Watches)))
	if err != nil {
		return st, err
	}
	if row.NextRequestAt.After(time.Unix(0, 0)) {
		st.NextRequestMS = row.NextRequestAt.UnixMilli()
	}
	st.BlockedReason, st.LastError, st.Failures = row.BlockedReason, row.LastError, int(row.Failures)
	return st, nil
}

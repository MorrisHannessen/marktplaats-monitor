package store

import (
	"context"
	"time"

	"marktplaats-monitor/internal/db"
)

// OAuthClientIdle is how long a client that never got a Toestaan is kept.
const OAuthClientIdle = 24 * time.Hour

// oauthCleanBatch and oauthCleanBatches bound one cleanup: a flood is cleared
// over several rounds, without one long delete.
const (
	oauthCleanBatch   = 500
	oauthCleanBatches = 20
)

// DeleteUnusedOAuthClients deletes the clients stored before before that
// never got a Toestaan, in batches (#110), and returns how many went.
func (s *Store) DeleteUnusedOAuthClients(ctx context.Context, before time.Time) (int64, error) {
	var total int64
	for range oauthCleanBatches {
		n, err := s.Queries.DeleteUnusedOAuthClients(ctx, db.DeleteUnusedOAuthClientsParams{Before: before, Max: oauthCleanBatch})
		total += n
		if err != nil || n < oauthCleanBatch {
			return total, err
		}
	}
	return total, nil
}

package store

import (
	"testing"
	"time"

	"marktplaats-monitor/internal/i18n"
)

// The cleanup deletes in batches, oldest first, and keeps a client with a
// grant even if it was never used (#110).
func TestDeleteUnusedOAuthClientsInBatches(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	user, err := s.CreateAccount("ik@voorbeeld.nl", "old password 123", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(ctx, `INSERT INTO oauth_clients (client_id, kind, name, redirect_uris, registered_by, created_at)
		SELECT 'mmc_' || i, 'registered', 'X', ARRAY['https://app.example/cb'], '203.0.113.5', now() - interval '2 days'
		FROM generate_series(1, $1::int) AS i`, oauthCleanBatch+10); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(ctx, `INSERT INTO oauth_grants (user_id, client_id, redirect_host, scope, resource, created_at)
		VALUES ($1, 'mmc_1', 'app.example', 'mcp', 'https://monitor.example/mcp', now())`, user); err != nil {
		t.Fatal(err)
	}
	n, err := s.DeleteUnusedOAuthClients(ctx, time.Now().Add(-OAuthClientIdle))
	if err != nil || n != oauthCleanBatch+9 {
		t.Fatalf("deleted %d (%v), want %d", n, err, oauthCleanBatch+9)
	}
	var left string
	if err := s.DB.QueryRow(ctx, `SELECT string_agg(client_id, ',') FROM oauth_clients WHERE kind = 'registered'`).Scan(&left); err != nil || left != "mmc_1" {
		t.Fatalf("left %q (%v), want mmc_1", left, err)
	}
}

package testkit

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ScraperRole is the database role the scrapers sign in with (#137). It may read
// and write only what a scraper's queries need, and none of the secrets.
const ScraperRole = "monitor_scraper"

// ensureRoles creates the scrapers' role on a test server whose first-start
// script predates it. Roles belong to the whole server, and a migration grants
// to the role only when it exists, so this runs before the template migrates.
func ensureRoles(ctx context.Context, conn *pgx.Conn) error {
	_, err := conn.Exec(ctx, "CREATE ROLE "+pgx.Identifier{ScraperRole}.Sanitize()+" NOLOGIN")
	// Another package's test binary may have made it a moment ago.
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "42710" {
		return nil
	}
	return err
}

// AsRole returns a pool on pool's database whose connections act as role, as
// that role's own login would: SET ROLE leaves only the role's rights.
func AsRole(t testing.TB, pool *pgxpool.Pool, role string) *pgxpool.Pool {
	t.Helper()
	cfg := pool.Config()
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, "SET ROLE "+pgx.Identifier{role}.Sanitize())
		return err
	}
	as, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(as.Close)
	return as
}

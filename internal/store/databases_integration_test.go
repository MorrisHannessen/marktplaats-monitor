//go:build integration

package store

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"marktplaats-monitor/internal/testkit"
)

// These tests need real databases, for example the Compose stack published with
// compose.dev.yaml. Any account works; the superusers are what the other
// integration tests need:
//
//	TEST_DATABASE_URL=postgres://postgres:...@127.0.0.1:5432/postgres?sslmode=disable \
//	TEST_MONGO_URL=mongodb://root:...@127.0.0.1:27017/?authSource=admin \
//	go test -tags=integration -run TestOpenDatabasesIntegration ./internal/store

func TestOpenDatabasesIntegration(t *testing.T) {
	postgresURL, mongoURL := os.Getenv("TEST_DATABASE_URL"), os.Getenv("TEST_MONGO_URL")
	if postgresURL == "" || mongoURL == "" {
		testkit.SkipWithoutDatabase(t, "set TEST_DATABASE_URL and TEST_MONGO_URL to run")
	}
	probe, err := pgxpool.New(t.Context(), postgresURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(probe.Close)

	t.Run("both connect", func(t *testing.T) {
		appName := testApplicationName()
		dbs, err := OpenDatabases(t.Context(), withApplicationName(t, postgresURL, appName), mongoURL, "")
		if err != nil {
			t.Fatalf("OpenDatabases() error = %v", err)
		}
		if dbs.Postgres == nil || dbs.Mongo == nil {
			t.Fatalf("OpenDatabases() = %+v, want both databases", dbs)
		}
		if got := dbs.Mongo.Name(); got != DefaultMongoDatabase {
			t.Errorf("Mongo database = %q, want %q", got, DefaultMongoDatabase)
		}
		if got := countConnections(t, probe, appName); got == 0 {
			t.Fatal("no Postgres connection with the test application_name; the count below would prove nothing")
		}
		if err := dbs.Close(); err != nil {
			t.Fatalf("Close() error = %v", err)
		}
		waitForNoConnections(t, probe, appName)
	})

	t.Run("mongo failure closes postgres", func(t *testing.T) {
		appName := testApplicationName()
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		_, err := OpenDatabases(ctx, withApplicationName(t, postgresURL, appName), "mongodb://monitor:x@127.0.0.1:1/?authSource=monitor", "")
		if err == nil {
			t.Fatal("OpenDatabases() error = nil, want the unreachable MongoDB to fail")
		}
		waitForNoConnections(t, probe, appName)
	})
}

func testApplicationName() string {
	return fmt.Sprintf("open-databases-test-%d", time.Now().UnixNano())
}

func withApplicationName(t *testing.T, postgresURL, name string) string {
	t.Helper()
	u, err := url.Parse(postgresURL)
	if err != nil {
		t.Fatalf("TEST_DATABASE_URL must be a URL: %v", err)
	}
	q := u.Query()
	q.Set("application_name", name)
	u.RawQuery = q.Encode()
	return u.String()
}

func countConnections(t *testing.T, probe *pgxpool.Pool, appName string) int {
	t.Helper()
	var n int
	if err := probe.QueryRow(t.Context(), "SELECT count(*) FROM pg_stat_activity WHERE application_name = $1", appName).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// waitForNoConnections allows the server a moment to end backends whose client
// has already disconnected.
func waitForNoConnections(t *testing.T, probe *pgxpool.Pool, appName string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		n := countConnections(t, probe, appName)
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d Postgres connections still open after Close", n)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

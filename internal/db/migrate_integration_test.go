//go:build integration

package db

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
)

// These tests need a Postgres user that can create and drop databases, such as
// the superuser of the Compose stack published with compose.dev.yaml:
//
//	TEST_DATABASE_URL='postgres://postgres:...@127.0.0.1:5432/postgres?sslmode=disable' \
//	go test -tags=integration ./internal/db
//
// Each test uses its own database and drops it afterwards. The privileges of
// the real monitor_migrate and monitor_app roles are tested in src
// (TestDatabaseUsersIntegration).

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// newTestDatabase creates an empty database and returns its URL.
func newTestDatabase(t *testing.T) string {
	t.Helper()
	adminURL := os.Getenv("TEST_DATABASE_URL")
	if adminURL == "" {
		skipWithoutDatabase(t, "set TEST_DATABASE_URL to run")
	}
	admin, err := pgx.Connect(t.Context(), adminURL)
	if err != nil {
		t.Fatal(err)
	}
	suffix := make([]byte, 8)
	rand.Read(suffix)
	name := "migrate_test_" + hex.EncodeToString(suffix)
	if _, err = admin.Exec(t.Context(), "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := admin.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			t.Errorf("drop test database: %v", err)
		}
		admin.Close(ctx)
	})
	u, err := url.Parse(adminURL)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	return u.String()
}

func openPool(t *testing.T, databaseURL string) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(t.Context(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func appliedVersions(t *testing.T, pool *pgxpool.Pool) []int64 {
	t.Helper()
	rows, err := pool.Query(t.Context(), "SELECT version_id FROM "+versionTable+" ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	versions, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		t.Fatal(err)
	}
	return versions
}

func TestMigrate(t *testing.T) {
	t.Parallel()
	pool := openPool(t, newTestDatabase(t))
	versions, err := CheckVersion(t.Context(), pool)
	if !errors.Is(err, ErrMigrationsPending) || versions != (Versions{Database: 0, Code: codeVersion}) {
		t.Fatalf("CheckVersion() before migrate = %+v, %v; want version 0 and ErrMigrationsPending", versions, err)
	}
	if err = Migrate(t.Context(), pool, quiet); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	if versions, err = CheckVersion(t.Context(), pool); err != nil || versions != (Versions{Database: codeVersion, Code: codeVersion}) {
		t.Fatalf("CheckVersion() after migrate = %+v, %v; want version %d", versions, err, codeVersion)
	}
	var citext bool
	if err = pool.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM pg_extension WHERE extname = 'citext')").Scan(&citext); err != nil || !citext {
		t.Errorf("citext extension installed = %v, %v; want true", citext, err)
	}
	applied := appliedVersions(t, pool)
	if err = Migrate(t.Context(), pool, quiet); err != nil {
		t.Fatalf("second Migrate() error = %v", err)
	}
	if again := appliedVersions(t, pool); len(again) != len(applied) {
		t.Errorf("second Migrate() changed the applied versions from %v to %v", applied, again)
	}
}

// TestRolesMigration runs 00004 on a database with data: accounts become normal
// users, the owner signs in again, and an account stays signed in.
func TestRolesMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	pool := openPool(t, newTestDatabase(t))
	if err := ensureVersionSchema(ctx, pool); err != nil {
		t.Fatal(err)
	}
	provider, closeDB, err := newProvider(pool)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDB()
	if _, err = provider.UpTo(ctx, 3); err != nil {
		t.Fatal(err)
	}
	var user string
	if err = pool.QueryRow(ctx, `INSERT INTO users (email, salt, password_hash) VALUES ('ann@example.com', '\x00', '\x00') RETURNING id`).Scan(&user); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES (sha256('owner'), NULL, now() + interval '1 day'), (sha256('ann'), $1, now() + interval '1 day')`, user); err != nil {
		t.Fatal(err)
	}
	if _, err = provider.UpTo(ctx, 4); err != nil {
		t.Fatal(err)
	}
	var role string
	if err = pool.QueryRow(ctx, `SELECT role FROM users WHERE id = $1`, user).Scan(&role); err != nil || role != "user" {
		t.Errorf("existing account has role %q, %v; want user", role, err)
	}
	var left []string
	rows, err := pool.Query(ctx, `SELECT user_id::text FROM sessions`)
	if err != nil {
		t.Fatal(err)
	}
	if left, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		t.Fatalf("a session without an account is left: %v", err)
	}
	if len(left) != 1 || left[0] != user {
		t.Errorf("sessions left: %v, want only %s", left, user)
	}
}

// TestEveryFiveMinutesMigration: products saved with another interval move to
// 5 minutes, with a new revision, and one that would wait longer is due within 5.
func TestEveryFiveMinutesMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	pool := openPool(t, newTestDatabase(t))
	if err := ensureVersionSchema(ctx, pool); err != nil {
		t.Fatal(err)
	}
	provider, closeDB, err := newProvider(pool)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDB()
	if _, err = provider.UpTo(ctx, 14); err != nil {
		t.Fatal(err)
	}
	user := mustInsert(t, pool, "users", validUser("ann@example.com"))
	hourly := mustInsert(t, pool, "watches", validWatch(user).with("interval_seconds", 3600, "next_poll_at", time.Now().Add(time.Hour)))
	fast := mustInsert(t, pool, "watches", validWatch(user).with("interval_seconds", 60, "next_poll_at", time.Unix(0, 0)))
	same := mustInsert(t, pool, "watches", validWatch(user))
	if _, err = provider.UpTo(ctx, 15); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		id       string
		revision int64
		due      time.Duration
	}{{hourly, 2, 5 * time.Minute}, {fast, 2, 0}, {same, 1, 0}} {
		var interval int32
		var revision int64
		var next time.Time
		if err := pool.QueryRow(ctx, `SELECT interval_seconds, revision, next_poll_at FROM watches WHERE id = $1`, c.id).Scan(&interval, &revision, &next); err != nil {
			t.Fatal(err)
		}
		if interval != 300 || revision != c.revision || time.Until(next) > c.due+time.Minute {
			t.Errorf("watch %s: %d seconds, revision %d, due %v; want 300, %d, within %v", c.id, interval, revision, next, c.revision, c.due)
		}
	}
}

// TestBuyRulesMigration: products made before the Koopregels get them off,
// and their other settings and revision stay as they were.
func TestBuyRulesMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	pool := openPool(t, newTestDatabase(t))
	if err := ensureVersionSchema(ctx, pool); err != nil {
		t.Fatal(err)
	}
	provider, closeDB, err := newProvider(pool)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDB()
	const buyRules = 25 // 00025_buy_rules.sql
	if _, err = provider.UpTo(ctx, buyRules-1); err != nil {
		t.Fatal(err)
	}
	user := mustInsert(t, pool, "users", validUser("ann@example.com"))
	watch := mustInsert(t, pool, "watches", validWatch(user).with("query", "steam deck"))
	if _, err = provider.UpTo(ctx, buyRules); err != nil {
		t.Fatal(err)
	}
	var rules, query string
	var revision, buyRevision int64
	if err := pool.QueryRow(ctx, `SELECT buy_rules::text, buy_rules_revision, query, revision FROM watches WHERE id = $1`, watch).Scan(&rules, &buyRevision, &query, &revision); err != nil {
		t.Fatal(err)
	}
	if rules != `{"mode": "off", "version": 1}` || buyRevision != 1 || query != "steam deck" || revision != 1 {
		t.Errorf("after the migration: %s, buy revision %d, %q, revision %d", rules, buyRevision, query, revision)
	}
	if _, err = provider.DownTo(ctx, buyRules-1); err != nil {
		t.Fatalf("down: %v", err)
	}
}

// The scrapers' role (#137) gets its grants and the ai_usage policy, and loses
// all of them again, table and column ones, when the migration is undone.
func TestScraperRoleMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	pool := openPool(t, newTestDatabase(t))
	// Roles belong to the whole server, and other tests' databases use it too.
	if _, err := pool.Exec(ctx, "CREATE ROLE monitor_scraper NOLOGIN"); err != nil {
		if pgErr, ok := errors.AsType[*pgconn.PgError](err); !ok || pgErr.Code != "42710" {
			t.Fatal(err)
		}
	}
	if err := ensureVersionSchema(ctx, pool); err != nil {
		t.Fatal(err)
	}
	provider, closeDB, err := newProvider(pool)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDB()
	const scraperRole = 31 // 00031_scraper_role.sql
	grants := func() (tables, columns, policies int) {
		t.Helper()
		err := pool.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM pg_class c, aclexplode(c.relacl) a WHERE a.grantee = 'monitor_scraper'::regrole),
			(SELECT count(*) FROM pg_attribute att, aclexplode(att.attacl) a WHERE a.grantee = 'monitor_scraper'::regrole),
			(SELECT count(*) FROM pg_policy)`).Scan(&tables, &columns, &policies)
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	if _, err = provider.UpTo(ctx, scraperRole); err != nil {
		t.Fatal(err)
	}
	if tables, columns, policies := grants(); tables == 0 || columns == 0 || policies != 1 {
		t.Fatalf("after the migration: %d table grants, %d column grants, %d policies", tables, columns, policies)
	}
	if _, err = provider.DownTo(ctx, scraperRole-1); err != nil {
		t.Fatalf("down: %v", err)
	}
	if tables, columns, policies := grants(); tables != 0 || columns != 0 || policies != 0 {
		t.Fatalf("after down: %d table grants, %d column grants, %d policies", tables, columns, policies)
	}
}

// TestMigrateConcurrent runs several migrate processes on an empty database
// at once, as two deploys started together would. Each has its own pool, like
// a separate process, and all start together; the race on creating the goose
// schema only shows up some of the time, hence the rounds.
func TestMigrateConcurrent(t *testing.T) {
	t.Parallel()
	for round := range 5 {
		databaseURL := newTestDatabase(t)
		pools := make([]*pgxpool.Pool, 8)
		for i := range pools {
			pools[i] = openPool(t, databaseURL)
			if err := pools[i].Ping(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make(chan error, len(pools))
		for _, pool := range pools {
			wg.Go(func() {
				<-start
				errs <- Migrate(t.Context(), pool, quiet)
			})
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("round %d: Migrate() error = %v", round, err)
			}
		}
		// Version 0 is the row goose inserts when it creates the table.
		seen := map[int64]int{}
		for _, version := range appliedVersions(t, pools[0]) {
			seen[version]++
		}
		for version := int64(0); version <= codeVersion; version++ {
			if seen[version] != 1 {
				t.Errorf("round %d: version %d recorded %d times, want once (all: %v)", round, version, seen[version], seen)
			}
		}
	}
}

// TestMigrateTakesTurns checks that the advisory lock makes concurrent
// migrate runs take turns: a slow migration that counts its runs must run
// once, however many processes start it together.
func TestMigrateTakesTurns(t *testing.T) {
	t.Parallel()
	databaseURL := newTestDatabase(t)
	setup := openPool(t, databaseURL)
	// Migrate first: on a new database goose's own retry while creating its
	// version table would make the runs take turns even without the lock.
	if err := Migrate(t.Context(), setup, quiet); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	if _, err := setup.Exec(t.Context(), "CREATE TABLE migration_runs (at timestamptz NOT NULL DEFAULT now())"); err != nil {
		t.Fatal(err)
	}
	slow := goose.NewGoMigration(codeVersion+1, &goose.GoFunc{RunTx: func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "SELECT pg_sleep(0.3); INSERT INTO migration_runs DEFAULT VALUES")
		return err
	}}, nil)
	pools := make([]*pgxpool.Pool, 4)
	for i := range pools {
		pools[i] = openPool(t, databaseURL)
	}
	var wg sync.WaitGroup
	errs := make(chan error, len(pools))
	for _, pool := range pools {
		wg.Go(func() { errs <- migrate(t.Context(), pool, quiet, goose.WithGoMigrations(slow)) })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("migrate() error = %v", err)
		}
	}
	var runs int
	if err := setup.QueryRow(t.Context(), "SELECT count(*) FROM migration_runs").Scan(&runs); err != nil {
		t.Fatal(err)
	}
	if runs != 1 {
		t.Errorf("the slow migration ran %d times, want once", runs)
	}
}

// TestNewerDatabase stands in for a rollback: an older build starts, and runs
// migrate, against a database a newer build has migrated further.
func TestNewerDatabase(t *testing.T) {
	t.Parallel()
	pool := openPool(t, newTestDatabase(t))
	if err := Migrate(t.Context(), pool, quiet); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	newer := codeVersion + 1
	if _, err := pool.Exec(t.Context(), "INSERT INTO "+versionTable+" (version_id, is_applied) VALUES ($1, true)", newer); err != nil {
		t.Fatal(err)
	}
	versions, err := CheckVersion(t.Context(), pool)
	if err != nil || versions != (Versions{Database: newer, Code: codeVersion}) {
		t.Fatalf("CheckVersion() = %+v, %v; want version %d accepted", versions, err, newer)
	}
	if err = Migrate(t.Context(), pool, quiet); err != nil {
		t.Fatalf("Migrate() of the older build error = %v", err)
	}
	if got := appliedVersions(t, pool); got[len(got)-1] != newer {
		t.Errorf("applied versions = %v, want %d kept last", got, newer)
	}
}

func TestCheckVersionOlderDatabase(t *testing.T) {
	t.Parallel()
	pool := openPool(t, newTestDatabase(t))
	if err := Migrate(t.Context(), pool, quiet); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	if _, err := pool.Exec(t.Context(), "DELETE FROM "+versionTable+" WHERE version_id = $1", codeVersion); err != nil {
		t.Fatal(err)
	}
	if versions, err := CheckVersion(t.Context(), pool); !errors.Is(err, ErrMigrationsPending) || versions.Database != codeVersion-1 {
		t.Fatalf("CheckVersion() = %+v, %v; want version %d and ErrMigrationsPending", versions, err, codeVersion-1)
	}
}

// skipWithoutDatabase skips a test whose database URL is not set, unless
// REQUIRE_DATABASE_TESTS is set (as in CI), where a missing URL must fail
// instead of passing silently.
func skipWithoutDatabase(t *testing.T, message string) {
	t.Helper()
	if os.Getenv("REQUIRE_DATABASE_TESTS") != "" {
		t.Fatal(message + "; REQUIRE_DATABASE_TESTS is set")
	}
	t.Skip(message)
}

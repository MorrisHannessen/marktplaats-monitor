// Package testkit gives tests their own Postgres and MongoDB databases.
//
// The tests that need them run against databases such as the Compose stack
// published with compose.dev.yaml, signed in as accounts that may create and
// drop databases:
//
//	TEST_DATABASE_URL=postgres://postgres:...@127.0.0.1:5432/postgres?sslmode=disable \
//	TEST_MONGO_URL=mongodb://root:...@127.0.0.1:27017/?authSource=admin \
//	go test ./...
//
// Without them those tests skip. Each test gets a database of its own in both,
// dropped afterwards. The Postgres ones are copies of one migrated template per
// test binary, which is much faster than migrating each; a package's TestMain
// calls DropTemplate when its tests are done.
package testkit

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/products"
	"marktplaats-monitor/internal/secrets"
)

// Keys returns the app key of the tests.
func Keys(t testing.TB) *secrets.Keys {
	t.Helper()
	keys, err := secrets.New(bytes.Repeat([]byte("t"), 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

// SkipWithoutDatabase skips a test whose database URL is not set, unless
// REQUIRE_DATABASE_TESTS is set (as in CI), where a missing URL must fail
// instead of passing silently.
func SkipWithoutDatabase(t testing.TB, message string) {
	t.Helper()
	if os.Getenv("REQUIRE_DATABASE_TESTS") != "" {
		t.Fatal(message + "; REQUIRE_DATABASE_TESTS is set")
	}
	t.Skip(message)
}

var template struct {
	once  sync.Once
	admin string // TEST_DATABASE_URL
	name  string
	err   error
}

func randomName(prefix string) string {
	b := make([]byte, 8)
	rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func databaseURL(admin, name string) string {
	u, err := url.Parse(admin)
	if err != nil {
		panic(err)
	}
	u.Path = "/" + name
	return u.String()
}

// migratedTemplate creates the template database once per test run.
func migratedTemplate(admin string) (string, error) {
	template.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		template.admin, template.name = admin, randomName("test_template_")
		conn, err := pgx.Connect(ctx, admin)
		if err != nil {
			template.err = err
			return
		}
		defer conn.Close(ctx)
		if err = ensureRoles(ctx, conn); err != nil {
			template.err = err
			return
		}
		if _, err = conn.Exec(ctx, "CREATE DATABASE "+template.name); err != nil {
			template.err = err
			return
		}
		pool, err := pgxpool.New(ctx, databaseURL(admin, template.name))
		if err != nil {
			template.err = err
			return
		}
		// A template must have no connections while it is copied.
		defer pool.Close()
		template.err = db.Migrate(ctx, pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
	})
	return template.name, template.err
}

func DropTemplate() {
	if template.name == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, template.admin)
	if err != nil {
		return
	}
	defer conn.Close(ctx)
	_, _ = conn.Exec(ctx, "DROP DATABASE IF EXISTS "+template.name+" WITH (FORCE)")
}

// testPostgres returns a pool on a fresh, migrated database.
func Postgres(t testing.TB) *pgxpool.Pool {
	t.Helper()
	admin := os.Getenv("TEST_DATABASE_URL")
	if admin == "" {
		SkipWithoutDatabase(t, "set TEST_DATABASE_URL to run")
	}
	source, err := migratedTemplate(admin)
	if err != nil {
		t.Fatalf("prepare template database: %v", err)
	}
	conn, err := pgx.Connect(t.Context(), admin)
	if err != nil {
		t.Fatal(err)
	}
	name := randomName("test_")
	if _, err = conn.Exec(t.Context(), fmt.Sprintf("CREATE DATABASE %s TEMPLATE %s", name, source)); err != nil {
		conn.Close(context.Background())
		t.Fatal(err)
	}
	pool, err := pgxpool.New(t.Context(), databaseURL(admin, name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := conn.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			t.Errorf("drop test database: %v", err)
		}
		conn.Close(ctx)
	})
	return pool
}

// AdminEmail is the email of the account Admin returns.
const AdminEmail = "admin@example.com"

// AdminID returns the ID of the test database's admin account, which it makes
// the first time. Its password hash matches no password: tests that sign in make
// an account of their own.
func AdminID(ctx context.Context, pool *pgxpool.Pool) (string, error) {
	var id string
	err := pool.QueryRow(ctx, `
		INSERT INTO users (email, salt, password_hash, role) VALUES ($1, '\x00', '\x00', 'admin')
		ON CONFLICT (email) DO UPDATE SET role = 'admin'
		RETURNING id`, AdminEmail).Scan(&id)
	return id, err
}

// Admin is AdminID for a test, with the AI buyer switched on for it (#83):
// most tests of the buyer need it on, and TestBuyerOffByDefault checks that
// a new admin starts with it off.
func Admin(t testing.TB, pool *pgxpool.Pool) string {
	t.Helper()
	id, err := AdminID(t.Context(), pool)
	if err != nil {
		t.Fatal(err)
	}
	EnableBuyer(t, pool, id)
	return id
}

// EnableBuyer switches the AI buyer on for an account, as an admin does on
// the Gebruikers page (#83).
func EnableBuyer(t testing.TB, pool *pgxpool.Pool, account string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO buyer_switches (user_id, enabled_at, updated_at) VALUES ($1, now(), now())
		ON CONFLICT (user_id) DO UPDATE SET enabled_at = now(), stopped_at = NULL, stopped_via = '', updated_at = now()`, account); err != nil {
		t.Fatal(err)
	}
}

// testMongo returns the products store on a fresh MongoDB database with the
// collections, validators and indexes the migrate command sets up.
func Mongo(t testing.TB) *products.Store {
	t.Helper()
	uri := os.Getenv("TEST_MONGO_URL")
	if uri == "" {
		SkipWithoutDatabase(t, "set TEST_MONGO_URL to run")
	}
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatal(err)
	}
	database := client.Database(randomName("test_"))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := database.Drop(ctx); err != nil {
			t.Errorf("drop test mongodb database: %v", err)
		}
		_ = client.Disconnect(ctx)
	})
	store := products.New(database)
	if err = store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	return store
}

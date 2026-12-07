//go:build integration

package store

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"marktplaats-monitor/internal/products"
	"marktplaats-monitor/internal/testkit"
)

// TestDatabaseUsersIntegration checks the accounts that the first-start
// scripts in config/postgres-init and config/mongo-init create: the migrate
// users can prepare the schema, and the app users can work with rows and
// documents but cannot change the schema. Run it only against a throwaway
// Compose stack published with compose.dev.yaml: it migrates the monitor
// databases themselves and writes a test table and test documents there,
// which it removes again afterwards.
//
//	TEST_MIGRATE_DATABASE_URL=postgres://monitor_migrate:...@127.0.0.1:5432/monitor?sslmode=disable
//	TEST_APP_DATABASE_URL=postgres://monitor_app:...@127.0.0.1:5432/monitor?sslmode=disable
//	TEST_SCRAPER_DATABASE_URL=postgres://monitor_scraper:...@127.0.0.1:5432/monitor?sslmode=disable
//	TEST_MIGRATE_MONGO_URL=mongodb://monitor_migrate:...@127.0.0.1:27017/?authSource=monitor
//	TEST_APP_MONGO_URL=mongodb://monitor_app:...@127.0.0.1:27017/?authSource=monitor
func TestDatabaseUsersIntegration(t *testing.T) {
	urls := map[string]string{}
	for _, key := range []string{"TEST_MIGRATE_DATABASE_URL", "TEST_APP_DATABASE_URL", "TEST_MIGRATE_MONGO_URL", "TEST_APP_MONGO_URL"} {
		if urls[key] = os.Getenv(key); urls[key] == "" {
			testkit.SkipWithoutDatabase(t, "set TEST_MIGRATE_DATABASE_URL, TEST_APP_DATABASE_URL, TEST_MIGRATE_MONGO_URL and TEST_APP_MONGO_URL to run")
		}
	}
	open := func(postgresURL, mongoURL string) *Databases {
		t.Helper()
		dbs, err := OpenDatabases(t.Context(), postgresURL, mongoURL, DefaultMongoDatabase)
		if err != nil {
			t.Fatalf("OpenDatabases() error = %v", err)
		}
		t.Cleanup(func() {
			if err := dbs.Close(); err != nil {
				t.Errorf("Close() error = %v", err)
			}
		})
		return dbs
	}
	migrator := open(urls["TEST_MIGRATE_DATABASE_URL"], urls["TEST_MIGRATE_MONGO_URL"])
	app := open(urls["TEST_APP_DATABASE_URL"], urls["TEST_APP_MONGO_URL"])

	// Forget the MongoDB setup version, as on a fresh volume, so the check
	// below proves this migrate run set it up, not an earlier one.
	if _, err := migrator.Mongo.Collection("schema_info").DeleteOne(t.Context(), bson.D{{Key: "_id", Value: "collections"}}); err != nil {
		t.Fatalf("reset schema_info as migrate: %v", err)
	}
	if err := MigrateDatabases(t.Context(), migrator, products.DefaultSearchRetention); err != nil {
		t.Fatalf("MigrateDatabases() as the migrate users error = %v", err)
	}
	if err := app.CheckSchemas(t.Context()); err != nil {
		t.Fatalf("CheckSchemas() as the app users error = %v", err)
	}
	// The scrapers' login (#137), as the first-start script or db-users made it:
	// it signs in, checks the schema, and reads no secret.
	t.Run("scraper", func(t *testing.T) {
		scraperURL := os.Getenv("TEST_SCRAPER_DATABASE_URL")
		if scraperURL == "" {
			testkit.SkipWithoutDatabase(t, "set TEST_SCRAPER_DATABASE_URL to run")
		}
		scraper := open(scraperURL, urls["TEST_APP_MONGO_URL"])
		if err := scraper.CheckSchemas(t.Context()); err != nil {
			t.Fatalf("CheckSchemas() as the scrapers' login error = %v", err)
		}
		if _, err := scraper.Postgres.Exec(t.Context(), "SELECT count(*) FROM scrapers"); err != nil {
			t.Errorf("read scrapers: %v", err)
		}
		for _, query := range []string{"SELECT count(*) FROM marktplaats_sessions", "SELECT password_hash FROM users", "SELECT count(*) FROM telegram_credentials"} {
			if _, err := scraper.Postgres.Exec(t.Context(), query); !isInsufficientPrivilege(err) {
				t.Errorf("%s as the scrapers' login: %v", query, err)
			}
		}
		if err := connectTo(t, scraperURL, "postgres"); err == nil {
			t.Error("the scrapers' login signed in to the postgres database")
		}
	})
	suffix := randomHex(t)

	t.Run("postgres", func(t *testing.T) {
		// A table like the ones migrations will create: the app gets row access
		// through the default privileges, nothing more.
		table := "users_test_" + suffix
		if _, err := migrator.Postgres.Exec(t.Context(), "CREATE TABLE "+table+" (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, note text NOT NULL)"); err != nil {
			t.Fatalf("create table as migrate: %v", err)
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if _, err := migrator.Postgres.Exec(ctx, "DROP TABLE "+table); err != nil {
				t.Errorf("drop test table: %v", err)
			}
		})
		for _, sql := range []string{
			"INSERT INTO " + table + " (note) VALUES ('a')",
			"SELECT count(*) FROM " + table,
			"UPDATE " + table + " SET note = 'b'",
			"DELETE FROM " + table,
		} {
			if _, err := app.Postgres.Exec(t.Context(), sql); err != nil {
				t.Errorf("app %q: %v, want allowed", sql, err)
			}
		}
		for name, databaseURL := range map[string]string{"app": urls["TEST_APP_DATABASE_URL"], "migrate": urls["TEST_MIGRATE_DATABASE_URL"]} {
			if err := connectTo(t, databaseURL, "postgres"); !isInsufficientPrivilege(err) {
				t.Errorf("%s connects to database postgres: %v, want insufficient privilege (42501)", name, err)
			}
		}
		for _, sql := range []string{
			"CREATE TABLE app_made_" + suffix + " (id int)",
			"CREATE SCHEMA app_made_" + suffix,
			"ALTER TABLE " + table + " ADD COLUMN extra text",
			"TRUNCATE " + table,
			"DROP TABLE " + table,
			"INSERT INTO goose.db_version (version_id, is_applied) VALUES (999999, true)",
			"DELETE FROM goose.db_version",
			// Only the migrate login may change a role (make-admin).
			"UPDATE users SET role = 'admin'",
			"INSERT INTO users (email, salt, password_hash, role) VALUES ('x" + suffix + "@example.com', '\\x00', '\\x00', 'admin')",
		} {
			if _, err := app.Postgres.Exec(t.Context(), sql); !isInsufficientPrivilege(err) {
				t.Errorf("app %q: %v, want insufficient privilege (42501)", sql, err)
			}
		}
		// The app saves the AI model an admin chooses: app_state is covered by
		// the default privileges like every other table.
		if _, err := app.Postgres.Exec(t.Context(), "UPDATE app_state SET ai_model = ai_model"); err != nil {
			t.Errorf("app saves the AI model: %v, want allowed", err)
		}
		// What the web app itself does with an account still works, and a new
		// account gets the default role.
		email, other, english := "roles_"+suffix+"@example.com", "roles2_"+suffix+"@example.com", "roles3_"+suffix+"@example.com"
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if _, err := migrator.Postgres.Exec(ctx, "DELETE FROM users WHERE email IN ($1, $2, $3)", email, other, english); err != nil {
				t.Errorf("remove test accounts: %v", err)
			}
		})
		var role string
		if err := app.Postgres.QueryRow(t.Context(), "INSERT INTO users (email, salt, password_hash) VALUES ($1, '\\x00', '\\x00') RETURNING role", email).Scan(&role); err != nil || role != "user" {
			t.Errorf("app creates an account: role %q, %v; want user", role, err)
		}
		if _, err := app.Postgres.Exec(t.Context(), "UPDATE users SET email = email, salt = salt, password_hash = password_hash WHERE email = $1", email); err != nil {
			t.Errorf("app updates an account: %v, want allowed", err)
		}
		// The language column is the app's to write (00005_language.sql).
		var language string
		if err := app.Postgres.QueryRow(t.Context(), "SELECT language FROM users WHERE email = $1", email).Scan(&language); err != nil || language != "nl" {
			t.Errorf("a new account's language: %q, %v; want nl", language, err)
		}
		if _, err := app.Postgres.Exec(t.Context(), "UPDATE users SET language = 'en' WHERE email = $1", email); err != nil {
			t.Errorf("app saves an account's language: %v, want allowed", err)
		}
		if _, err := app.Postgres.Exec(t.Context(), "UPDATE users SET language = 'de' WHERE email = $1", email); err == nil {
			t.Errorf("app saved a language that doesn't exist")
		}
		if _, err := app.Postgres.Exec(t.Context(), "INSERT INTO users (email, salt, password_hash, language) VALUES ($1, '\\x00', '\\x00', 'en')", english); err != nil {
			t.Errorf("app creates an account in English: %v, want allowed", err)
		}
		// The app deletes and restores accounts (00010_account_page.sql).
		if _, err := app.Postgres.Exec(t.Context(), "UPDATE users SET deleted_at = now() WHERE email = $1", english); err != nil {
			t.Errorf("app deletes an account: %v, want allowed", err)
		}
		if _, err := app.Postgres.Exec(t.Context(), "UPDATE users SET deleted_at = NULL WHERE email = $1", english); err != nil {
			t.Errorf("app restores an account: %v, want allowed", err)
		}
		// The admin page blocks accounts, and sign-in notes its time
		// (00012_admin_accounts.sql); a role still only changes on the server.
		for _, sql := range []string{
			"UPDATE users SET blocked_at = now() WHERE email = $1",
			"UPDATE users SET blocked_at = NULL WHERE email = $1",
			"UPDATE users SET last_sign_in_at = now() WHERE email = $1",
		} {
			if _, err := app.Postgres.Exec(t.Context(), sql, english); err != nil {
				t.Errorf("app %q: %v, want allowed", sql, err)
			}
		}
		if _, err := app.Postgres.Exec(t.Context(), "UPDATE users SET blocked_at = now(), role = 'admin' WHERE email = $1", english); !isInsufficientPrivilege(err) {
			t.Errorf("app blocks and changes a role at once: %v, want insufficient privilege (42501)", err)
		}
		// Sign-up as the app reads the undo links (#17).
		if _, err := app.Postgres.Exec(t.Context(), "SELECT 1 FROM email_tokens WHERE purpose = 'undo' LIMIT 1"); err != nil {
			t.Errorf("app reads the undo links: %v, want allowed", err)
		}
		// The role commands run as the migrate login.
		if _, err := app.Postgres.Exec(t.Context(), "INSERT INTO users (email, salt, password_hash) VALUES ($1, '\\x00', '\\x00')", other); err != nil {
			t.Errorf("app creates an account: %v", err)
		}
		for _, admin := range []string{email, other} {
			if _, err := MakeAdmin(t.Context(), migrator.Postgres, admin); err != nil {
				t.Errorf("make-admin as migrate: %v", err)
			}
		}
		if _, err := RemoveAdmin(t.Context(), migrator.Postgres, other); err != nil {
			t.Errorf("remove-admin as migrate: %v", err)
		}
	})

	t.Run("mongo", func(t *testing.T) {
		store := products.New(app.Mongo)
		// Listing IDs must look like Marktplaats ones (m or a, then digits).
		sellerID := randomSellerID(t)
		listingID, watchID := "m"+strconv.FormatInt(sellerID, 10), randomUUID(t)
		now := time.Now()
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			for collection, filter := range map[string]bson.D{
				"listings": {{Key: "_id", Value: listingID}},
				"sellers":  {{Key: "_id", Value: sellerID}},
				"searches": {{Key: "watch_id", Value: watchID}},
			} {
				if _, err := migrator.Mongo.Collection(collection).DeleteMany(ctx, filter); err != nil {
					t.Errorf("remove test %s: %v", collection, err)
				}
			}
		})
		if err := store.UpsertListings(t.Context(), now, []products.SeenListing{{ID: listingID, Title: "Fiets", URL: "https://www.marktplaats.nl/v/" + listingID, PriceType: "FIXED", SellerID: &sellerID}}); err != nil {
			t.Errorf("app UpsertListings() error = %v", err)
		}
		if err := store.SetListingDetails(t.Context(), listingID, products.Details{CheckedAt: now}); err != nil {
			t.Errorf("app SetListingDetails() error = %v", err)
		}
		if err := store.UpsertSellers(t.Context(), now, []products.SeenSeller{{ID: sellerID, Name: "Test"}}); err != nil {
			t.Errorf("app UpsertSellers() error = %v", err)
		}
		if err := store.SetSellerProfile(t.Context(), sellerID, products.Profile{CheckedAt: now}); err != nil {
			t.Errorf("app SetSellerProfile() error = %v", err)
		}
		if _, err := store.InsertSearch(t.Context(), products.Search{WatchID: watchID, FetchedAt: now}); err != nil {
			t.Errorf("app InsertSearch() error = %v", err)
		}
		if found, err := store.FindSearches(t.Context(), watchID, 1); err != nil || len(found) != 1 {
			t.Errorf("app FindSearches() = %d searches, %v; want 1", len(found), err)
		}

		if err := store.EnsureSchema(t.Context()); !errors.Is(err, products.ErrNotAuthorized) {
			t.Errorf("app EnsureSchema() error = %v, want ErrNotAuthorized", err)
		}
		denied := map[string]func(ctx context.Context) error{
			"delete a listing": func(ctx context.Context) error {
				_, err := app.Mongo.Collection("listings").DeleteOne(ctx, bson.D{{Key: "_id", Value: listingID}})
				return err
			},
			"drop searches": func(ctx context.Context) error { return app.Mongo.Collection("searches").Drop(ctx) },
			"create a collection": func(ctx context.Context) error {
				return app.Mongo.CreateCollection(ctx, "app_made_"+suffix)
			},
			"write schema_info": func(ctx context.Context) error {
				_, err := app.Mongo.Collection("schema_info").UpdateOne(ctx, bson.D{{Key: "_id", Value: "collections"}}, bson.D{{Key: "$set", Value: bson.D{{Key: "version", Value: 0}}}})
				return err
			},
			"read another database": func(ctx context.Context) error {
				return app.Mongo.Client().Database("admin").Collection("system.users").FindOne(ctx, bson.D{}).Err()
			},
		}
		for name, try := range denied {
			if err := try(t.Context()); !isUnauthorized(err) {
				t.Errorf("app %s: %v, want unauthorized (13)", name, err)
			}
		}
	})
}

func isInsufficientPrivilege(err error) bool {
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	return ok && pgErr.Code == "42501"
}

// connectTo signs in to another database with the account of databaseURL.
func connectTo(t *testing.T, databaseURL, database string) error {
	t.Helper()
	u, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + database
	conn, err := pgx.Connect(t.Context(), u.String())
	if err == nil {
		conn.Close(t.Context())
	}
	return err
}

func isUnauthorized(err error) bool {
	serverErr, ok := errors.AsType[mongo.ServerError](err)
	return ok && serverErr.HasErrorCode(13)
}

func randomHex(t *testing.T) string {
	t.Helper()
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

// randomUUID is a random ID in the text form Postgres prints for uuid, which
// the searches validator requires for watch_id.
func randomUUID(t *testing.T) string {
	h := randomHex(t) + randomHex(t)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// randomSellerID is a positive ID far above real Marktplaats seller IDs.
func randomSellerID(t *testing.T) int64 {
	t.Helper()
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return int64(binary.BigEndian.Uint64(b)>>2) | 1<<60
}

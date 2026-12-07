package store

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/readpref"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/products"
)

// Postgres keeps what the app decides and MongoDB what Marktplaats tells us
// (see Store). The app connects to both at startup and checks that the migrate
// command has prepared them, so a wrong DATABASE_URL or MONGO_URL, or a
// skipped migrate step, fails fast.

const (
	DefaultMongoDatabase = "monitor"
	databasePingTimeout  = 10 * time.Second
	databaseRetryDelay   = 500 * time.Millisecond
	databaseCloseTimeout = 5 * time.Second
	// migrateTimeout bounds a migrate run. Building an index on a large
	// collection can take minutes; a hung run should still end.
	migrateTimeout = 15 * time.Minute
)

// Databases holds one shared pool per database for the whole process. A nil
// field means that database is not configured.
type Databases struct {
	Postgres *pgxpool.Pool
	Mongo    *mongo.Database
}

// OpenDatabases connects to every database whose URL is set and waits up to
// databasePingTimeout for each to answer. Errors never include the URLs,
// because they contain passwords.
func OpenDatabases(ctx context.Context, postgresURL, mongoURL, mongoDatabase string) (*Databases, error) {
	dbs := &Databases{}
	if postgresURL != "" {
		pool, err := openPostgres(ctx, postgresURL)
		if err != nil {
			return nil, err
		}
		dbs.Postgres = pool
	}
	if mongoURL != "" {
		db, err := openMongo(ctx, mongoURL, mongoDatabase)
		if err != nil {
			return nil, errors.Join(err, dbs.Close())
		}
		dbs.Mongo = db
	}
	return dbs, nil
}

func openPostgres(ctx context.Context, url string) (*pgxpool.Pool, error) {
	// Pool size and lifetimes keep the pgx defaults; tune them with pool_*
	// parameters in DATABASE_URL once there is real load to measure.
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse DATABASE_URL: %w", err)
	}
	// pgxpool connects lazily, so ping to find out now whether it works.
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, databasePingTimeout)
	defer cancel()
	// A ping makes one attempt and a refused connection fails at once, so keep
	// trying until the timeout: after a reboot Docker starts every container
	// together, without waiting for Postgres to become healthy.
	for {
		err = pool.Ping(pingCtx)
		if err == nil {
			return pool, nil
		}
		select {
		case <-pingCtx.Done():
			pool.Close()
			return nil, fmt.Errorf("connect postgres: %w", err)
		case <-time.After(databaseRetryDelay):
		}
	}
}

func openMongo(ctx context.Context, url, database string) (*mongo.Database, error) {
	if database == "" {
		database = DefaultMongoDatabase
	}
	// Pool size and timeouts keep the driver defaults until there is real load
	// to size them against.
	opts := options.Client().
		ApplyURI(url).
		SetAppName("marktplaats-monitor").
		SetServerAPIOptions(options.ServerAPI(options.ServerAPIVersion1))
	client, err := mongo.Connect(opts)
	if err != nil {
		return nil, fmt.Errorf("open mongodb: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, databasePingTimeout)
	defer cancel()
	if err = client.Ping(pingCtx, readpref.Primary()); err != nil {
		return nil, errors.Join(fmt.Errorf("connect mongodb: %w", err), disconnectMongo(client))
	}
	return client.Database(database), nil
}

// MigrateDatabases brings every connected database up to this build's schema:
// the goose migrations for Postgres and the collections, validators and
// indexes for MongoDB, with searchRetention for the search TTL. The migrate
// command runs it, signed in as the migrate users; the app never does.
func MigrateDatabases(ctx context.Context, d *Databases, searchRetention time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, migrateTimeout)
	defer cancel()
	if d.Postgres != nil {
		if err := db.Migrate(ctx, d.Postgres, slog.Default()); err != nil {
			return err
		}
	}
	if d.Mongo != nil {
		store := products.New(d.Mongo, products.WithSearchRetention(searchRetention))
		if err := store.EnsureSchema(ctx); err != nil {
			return fmt.Errorf("set up mongodb collections: %w", err)
		}
		versions, err := store.CheckSchema(ctx)
		if err != nil {
			return err
		}
		if versions.Database > versions.Code {
			slog.Warn("mongodb collections are newer than this build; left as they are", "database_version", versions.Database, "build_version", versions.Code)
		}
	}
	return nil
}

// CheckSchemas makes sure the migrate command has prepared every connected
// database for this build. A database prepared by a newer build is accepted
// with a warning: schema changes keep working for the previous build, so a
// rollback to an older image still starts.
func (d *Databases) CheckSchemas(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, databasePingTimeout)
	defer cancel()
	if d.Postgres != nil {
		versions, err := db.CheckVersion(ctx, d.Postgres)
		if err != nil {
			return err
		}
		if versions.Database > versions.Code {
			slog.Warn("postgres schema is newer than this build", "database_version", versions.Database, "build_version", versions.Code)
		}
	}
	if d.Mongo != nil {
		versions, err := products.New(d.Mongo).CheckSchema(ctx)
		if err != nil {
			return err
		}
		if versions.Database > versions.Code {
			slog.Warn("mongodb collections are newer than this build", "database_version", versions.Database, "build_version", versions.Code)
		}
	}
	return nil
}

// Close releases both pools. It is safe on a partly opened Databases.
func (d *Databases) Close() error {
	if d.Postgres != nil {
		d.Postgres.Close()
	}
	if d.Mongo != nil {
		return disconnectMongo(d.Mongo.Client())
	}
	return nil
}

func disconnectMongo(client *mongo.Client) error {
	ctx, cancel := context.WithTimeout(context.Background(), databaseCloseTimeout)
	defer cancel()
	if err := client.Disconnect(ctx); err != nil {
		return fmt.Errorf("disconnect mongodb: %w", err)
	}
	return nil
}

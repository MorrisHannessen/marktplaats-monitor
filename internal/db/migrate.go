// Package db holds the Postgres schema: the goose migrations in migrations/
// and the version check the app runs at startup. Only the migrate command
// changes the schema; the app signs in with a role that can read and write
// rows but not create or alter tables.
package db

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// versionTable is where goose records the applied migrations. It lives in its
// own schema because tables in public get the app's read and write privileges
// by default (config/postgres-init); the app may only read this one.
const (
	versionSchema = "goose"
	versionTable  = versionSchema + ".db_version"
)

// Lock waits: a second migrate run waits up to five minutes for the first to
// finish instead of applying the same migrations at the same time.
const (
	lockRetrySeconds = 1
	lockRetries      = 300
)

// Postgres error codes handled by this package.
const (
	codeUndefinedTable  = "42P01"
	codeInvalidSchema   = "3F000"
	codeInsufficientACL = "42501"
	codeUniqueViolation = "23505"
	codeDuplicateSchema = "42P06"
)

// ErrMigrationsPending means the database is missing migrations this build
// needs: run the migrate command first.
var ErrMigrationsPending = errors.New("migrations missing, run the migrate command")

// Versions compares the schema of a database with the one this build expects.
type Versions struct {
	// Database is the highest migration applied, 0 when none is.
	Database int64
	// Code is the highest migration in this build.
	Code int64
}

// Migrate applies the migrations this build has and the database does not.
// It is safe to run from several processes at once: a Postgres advisory lock
// makes them take turns. A database that a newer build already migrated
// further is left as it is.
func Migrate(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) error {
	return migrate(ctx, pool, logger)
}

// migrate is Migrate with extra goose options, which tests use to add
// migrations.
func migrate(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger, extra ...goose.ProviderOption) error {
	if err := ensureVersionSchema(ctx, pool); err != nil {
		return err
	}
	provider, closeDB, err := newProvider(pool, extra...)
	if err != nil {
		return err
	}
	defer closeDB()
	results, err := provider.Up(ctx)
	if err != nil {
		return fmt.Errorf("migrate postgres: %w", err)
	}
	for _, r := range results {
		logger.Info("applied postgres migration", "version", r.Source.Version, "file", path.Base(r.Source.Path), "duration", r.Duration)
	}
	versions, err := CheckVersion(ctx, pool)
	if err != nil {
		return err
	}
	if versions.Database > versions.Code {
		logger.Warn("postgres schema is newer than this build; left as it is", "database_version", versions.Database, "build_version", versions.Code)
	}
	return nil
}

// ensureVersionSchema creates the schema of the goose version table. The
// first-start script already did on a Compose volume; the migrate role owns
// the database, so it may create it elsewhere too. This runs before goose
// takes its lock, and two CREATE SCHEMA IF NOT EXISTS at the same moment can
// both miss the other's schema: the loser's error means it exists now.
func ensureVersionSchema(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS "+versionSchema)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.Code == codeUniqueViolation || pgErr.Code == codeDuplicateSchema) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("create %s schema: %w", versionSchema, err)
	}
	return nil
}

// newProvider returns a goose provider on pool. Call the returned function to
// release the database/sql handle; the pool stays open.
func newProvider(pool *pgxpool.Pool, extra ...goose.ProviderOption) (*goose.Provider, func(), error) {
	fsys, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		return nil, nil, err
	}
	locker, err := lock.NewPostgresSessionLocker(lock.WithLockTimeout(lockRetrySeconds, lockRetries))
	if err != nil {
		return nil, nil, err
	}
	sqlDB := stdlib.OpenDBFromPool(pool)
	opts := append([]goose.ProviderOption{
		goose.WithTableName(versionTable),
		goose.WithSessionLocker(locker),
		goose.WithDisableGlobalRegistry(true),
	}, extra...)
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, fsys, opts...)
	if err != nil {
		sqlDB.Close()
		return nil, nil, fmt.Errorf("load postgres migrations: %w", err)
	}
	return provider, func() { sqlDB.Close() }, nil
}

// CheckVersion reports which migrations the database has. It returns an error
// wrapping ErrMigrationsPending when migrations this build needs are missing.
// A database migrated further than this build is accepted: every migration
// must keep working for the previous build (see migrations/README.md), so an
// older image can still run after a rollback.
func CheckVersion(ctx context.Context, pool *pgxpool.Pool) (Versions, error) {
	versions := Versions{Code: codeVersion}
	err := pool.QueryRow(ctx, "SELECT coalesce(max(version_id), 0) FROM "+versionTable).Scan(&versions.Database)
	var pgErr *pgconn.PgError
	switch {
	case errors.As(err, &pgErr) && (pgErr.Code == codeUndefinedTable || pgErr.Code == codeInvalidSchema):
		versions.Database = 0
	case errors.As(err, &pgErr) && pgErr.Code == codeInsufficientACL:
		return versions, fmt.Errorf("read postgres schema version: the role needs SELECT on %s (see config/postgres-init): %w", versionTable, err)
	case err != nil:
		return versions, fmt.Errorf("read postgres schema version: %w", err)
	}
	if versions.Database < versions.Code {
		return versions, fmt.Errorf("postgres schema is at version %d, this build needs %d: %w", versions.Database, versions.Code, ErrMigrationsPending)
	}
	return versions, nil
}

// codeVersion is the highest migration embedded in this build.
var codeVersion = func() int64 {
	versions, err := migrationVersions()
	if err != nil {
		panic(err)
	}
	return versions[len(versions)-1]
}()

// migrationVersions returns the versions of the embedded migrations in order.
func migrationVersions() ([]int64, error) {
	entries, err := fs.ReadDir(migrationFiles, "migrations")
	if err != nil {
		return nil, err
	}
	var versions []int64
	for _, entry := range entries {
		if path.Ext(entry.Name()) != ".sql" {
			continue
		}
		version, err := goose.NumericComponent(entry.Name())
		if err != nil {
			return nil, fmt.Errorf("migration %s: %w", entry.Name(), err)
		}
		versions = append(versions, version)
	}
	if len(versions) == 0 {
		return nil, errors.New("no postgres migrations embedded")
	}
	return versions, nil
}

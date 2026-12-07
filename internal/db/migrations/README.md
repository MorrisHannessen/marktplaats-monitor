# Postgres migrations

[goose](https://github.com/pressly/goose) SQL migrations, embedded in the binary and applied by `marktplaats-monitor migrate` (the one-shot `migrate` service in Compose). The app itself never changes the schema: at startup it only checks that the database has every migration this build contains, and exits with "run the migrate command" otherwise.

- Name files `NNNNN_what_it_does.sql` with the next number. Never edit or renumber a migration that has been merged; add a new one.
- goose records applied versions in `goose.db_version`, a schema of its own where the app may only read.
- Tables created in `public` by the migrate role get `SELECT, INSERT, UPDATE, DELETE` for the app role automatically (default privileges, `config/postgres-init/01-roles.sql`), so migrations do not grant anything to the app themselves. The scrapers' role, `monitor_scraper`, is the opposite: it has no default privileges, so a migration that adds a table or column a scraper uses grants it explicitly, and `TestScraperPrivileges` lists every grant (see `00031_scraper_role.sql`). `users` is the exception: the app may write only the columns it is granted (see `00004_roles.sql`), so it can never change a role, and a migration that adds a column the app has to write grants that column too.
- The migrate role has `lock_timeout = 10s`: a migration that would wait longer for a lock held by the running app fails instead of stalling every query behind it. Run it again when the app is quieter, or split the change.

## Compatible with the previous release

A rollback runs the previous build against the migrated database, and once there are several app copies and scrapers, some of them still run the previous build while others already run the new one. So every migration must still work for the build before it:

- Allowed in one release: add a table, add a nullable column or one with a default, add an index, loosen a constraint.
- An index on a large, busy table: `CREATE INDEX CONCURRENTLY` in a migration with `-- +goose NO TRANSACTION`. It waits for open transactions, so start that migration with `SET lock_timeout = '5min';`. If it still fails it leaves an `INVALID` index behind that `IF NOT EXISTS` would keep, so put `DROP INDEX CONCURRENTLY IF EXISTS` for it first.
- Spread over two releases: dropping or renaming a column or table, adding `NOT NULL` or a stricter `CHECK`. First release: stop using it (or start writing it); a later release: drop it or tighten the rule.

The app accepts a database that is newer than itself for the same reason. The same rule applies to the MongoDB validators in `internal/products`.

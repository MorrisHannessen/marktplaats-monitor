# Development and tests

How the parts fit together is in [Architecture](ARCHITECTURE.md); where to change what is in [Building on it](BUILDING-ON-IT.md).

## With Docker

Docker is the recommended workflow; frontend and backend tests run during every build:

```sh
docker compose build; docker compose run --rm migrate; docker compose up -d   # see OPERATIONS.md, Updating
# Test without replacing the running app:
docker build --target test -t marktplaats-monitor-tests .
```

Or test only the frontend inside Docker:

```sh
docker build --target frontend -t marktplaats-monitor-frontend-tests .
```

The React app is one bundle: a file per screen in `frontend/src`, the typed API client in `api.ts`, the texts in `i18n/` and all tests in `frontend/tests/app.test.tsx`. No Vite configuration or frontend development service is used, so a frontend change shows after `docker compose up -d --build`. The generated `internal/web/static/app.js` is ignored by Git and Docker's build context; Docker always builds a fresh bundle from the lockfile.

### Email on your own PC

The `dev` profile adds [Mailpit](https://mailpit.axllent.org), which catches every email the app sends, so nothing reaches a real inbox. Put this in `.env` and run `docker compose up -d`:

```text
COMPOSE_PROFILES=dev
APP_URL=http://localhost:8080
SMTP_HOST=mailpit
SMTP_PORT=1025
SMTP_TLS=none
MAIL_FROM=Marktplaats Monitor <noreply@example.com>
```

Its inbox is at http://127.0.0.1:8025. "Vergeten?" on the log-in page then lands a reset email there within a few seconds. How the app sends email is in [OPERATIONS.md](OPERATIONS.md#email-and-password-reset).

## Without Docker

Optional development outside Docker requires Bun 1.4.4+ and Go 1.27+. Build React before running Go, because its bundle is embedded at compile time:

```powershell
Set-Location frontend
bun install --frozen-lockfile
bun run test
bun run build
Set-Location ..
go test ./...
go vet ./...
go run ./cmd/web serve
```

To run the app outside Docker against the databases, publish them on loopback with the development override and point the app at them. `compose.dev.yaml` is deliberately not named `compose.override.yaml`, so Compose never loads it on a server. Starting `migrate` with them prepares the schemas first. PowerShell does not read `.env`, so the second line copies the two app passwords and both keys from it into the session:

```powershell
docker compose -f compose.yaml -f compose.dev.yaml up -d postgres mongo migrate
Get-Content .env | Where-Object { $_ -match '^(POSTGRES_APP_PASSWORD|MONGO_APP_PASSWORD|APP_ENCRYPTION_KEY|SCRAPER_ENCRYPTION_KEY)=(\S*)' } | ForEach-Object { Set-Item "env:$($Matches[1])" $Matches[2] }
$env:DATABASE_URL = "postgres://monitor_app:$env:POSTGRES_APP_PASSWORD@127.0.0.1:5432/monitor?sslmode=disable"
$env:MONGO_URL = "mongodb://monitor_app:$env:MONGO_APP_PASSWORD@127.0.0.1:27017/?authSource=monitor"
go run ./cmd/web serve
```

Without `DATABASE_URL`, `MONGO_URL`, `APP_ENCRYPTION_KEY` and `SCRAPER_ENCRYPTION_KEY` (a different key, #137) the app does not start. A scraper needs `SCRAPER_ENCRYPTION_KEY`.

The web app does not search. For that, run a scraper in a second terminal the way compose runs it: signed in as `monitor_scraper`, with only `SCRAPER_ENCRYPTION_KEY` and no app key (#137), so a grant a scraper lacks shows up here too. With the databases up (above):

```powershell
Get-Content .env | Where-Object { $_ -match '^(POSTGRES_SCRAPER_PASSWORD|MONGO_APP_PASSWORD|SCRAPER_ENCRYPTION_KEY)=(\S*)' } | ForEach-Object { Set-Item "env:$($Matches[1])" $Matches[2] }
Remove-Item env:APP_ENCRYPTION_KEY, env:APP_ENCRYPTION_KEY_PREVIOUS -ErrorAction SilentlyContinue
$env:DATABASE_URL = "postgres://monitor_scraper:$env:POSTGRES_SCRAPER_PASSWORD@127.0.0.1:5432/monitor?sslmode=disable"
$env:MONGO_URL = "mongodb://monitor_app:$env:MONGO_APP_PASSWORD@127.0.0.1:27017/?authSource=monitor"
go run ./cmd/scraper run
```

## Generated database code

The Postgres queries are SQL in `internal/db/queries/`; [sqlc](https://sqlc.dev) generates the typed Go functions next to them. After changing a query or a migration, regenerate:

```sh
docker run --rm -v "${PWD}:/src" -w /src sqlc/sqlc:1.31.1 generate
```

CI fails when the generated code is out of date. Schema changes must keep working for the previous release; see the [migration rules](../internal/db/migrations/README.md).

## Database tests

The database integration tests (`go test -race -tags=integration ./...`) run against Postgres and MongoDB started from `compose.yaml`, with the real first-start scripts. To run them locally, use a throwaway stack with another project name and ports, so your real databases stay untouched: for example `docker compose -p monitor-test -f compose.yaml -f compose.dev.yaml up -d postgres mongo` with `POSTGRES_PORT` and `MONGO_PORT` set. Then set these variables:

- `TEST_DATABASE_URL` and `TEST_MONGO_URL`: the superusers (`postgres` on database `postgres`; `root` with `authSource=admin`). Most tests, in `internal/store`, `internal/monitor`, `internal/scraper` and `internal/web` as well as `internal/db` and `internal/products`, create and drop a database per test. Outside `internal/db` and `internal/products` these tests are not behind the `integration` tag, so `go test ./...` runs them too when the URLs are set.
- `TEST_MIGRATE_DATABASE_URL`, `TEST_APP_DATABASE_URL`, `TEST_MIGRATE_MONGO_URL` and `TEST_APP_MONGO_URL`: the `monitor_migrate` and `monitor_app` accounts on the `monitor` databases. `TestDatabaseUsersIntegration` migrates those databases and checks what each account may and may not do.
- `TEST_SCRAPER_DATABASE_URL`: the `monitor_scraper` account (#137) on the `monitor` database. With it, the same test checks that the scrapers' login can read what a scraper needs and not the secrets.

Tests whose URLs are missing are skipped, unless `REQUIRE_DATABASE_TESTS` is set, as it is in CI.

The AI buyer's fake sellers (`internal/buyer/sim`) are database tests like these: `go test ./internal/buyer/...` with the URLs set runs every script against a fake Marktplaats, with no network and no model ([Testing against fake sellers](BUYER.md#testing-against-fake-sellers)). With `BUYER_SIM_RESULTS=results.json` the run also writes its results, and `go run ./cmd/buyer-sim compare old.json new.json` shows what changed between two runs.

## What the tests cover

Every normal image build runs frontend tests, TypeScript checks, Go tests and `go vet` before compiling the runtime binary; the image build has no databases, so the tests that need one skip there and run in GitHub Actions. Tests use HTTP test servers, mocked frontend APIs and a fresh Postgres and MongoDB database per test, not repeated live requests. They cover separate baselines/history/outboxes, fair scheduling without request bursts, per-watch persistence and archive/restore, Telegram per account, exact money handling, filter encoding/validation, inclusive notification thresholds, bidding prices, deduplication, price drops, delivery retries, stale jobs, concurrency/cooldowns, block persistence, HTTP safety, persisted settings, conflicting writes, token redaction, cancellation during a save and live start/pause controls. React tests also cover field conversion, draft preservation during polling, offline recovery, accessible validation, keyboard tabs, archive/undo, Telegram discovery/test flows and unsaved-change confirmation.

## CI

Two workflows, both on GitHub's own runners and without secrets, so they run the same on a fork. Nothing is published or deployed.

- [`test.yml`](../.github/workflows/test.yml), on every push to `main` and every pull request:
  - `lint`: `gofmt`, `go mod tidy -diff`, staticcheck with the checks in [`staticcheck.conf`](../staticcheck.conf), no committed files in `output/`, a valid `caddy/Caddyfile`, and a secrets scan of the pushed commits.
  - `dependencies`: known vulnerabilities in the Go modules and the frontend packages.
  - `go`: the generated database code is current (`sqlc diff`), the frontend tests and `check:i18n`, `go vet`, and the Go tests with the race detector, including the database tests above against the real first-start scripts. Then it builds the image and starts the whole stack with Compose.
- [`image.yml`](../.github/workflows/image.yml), on pushes to `main` and pull requests that change the Dockerfile, the Compose files, `caddy/`, `config/`, the dependencies or the database schema: builds the image, scans it with Trivy, starts the stack from it with `compose.prod.yaml`, and checks the way in through Caddy.

### Security checks

| Check | Where | What it finds | Accepting a finding for now |
| --- | --- | --- | --- |
| gitleaks | `lint` | A key, token or password in the commits of a push or pull request, and what a merge's conflict resolution added (all of `HEAD`'s history when there is nothing to compare with) | Only a fake one in a test: end its line with the comment `// gitleaks:allow`, or allow the test file's path in [`.gitleaks.toml`](../.gitleaks.toml). [`.gitleaksignore`](../.gitleaksignore) takes single findings by fingerprint. A real secret is rotated and removed from the history, never accepted. |
| govulncheck | `dependencies` | Known holes in Go modules and the standard library, in code the app calls | None, on purpose: it reports only holes in code the app actually calls, so the fix is updating the module or Go. |
| osv-scanner | `dependencies` | Known holes in every package in `frontend/bun.lock`, also build-only ones | An `[[IgnoredVulns]]` entry in [`osv-scanner.toml`](../osv-scanner.toml) with `id`, `reason` and `ignoreUntil`. |
| Trivy | `image.yml` | High and critical holes with a fix in the image's OS packages and binaries | An entry in [`.trivyignore.yaml`](../.trivyignore.yaml) with `id`, `statement` and `expired_at`. |

An accepted finding fails again after its end date, so pick a short one (a month) and say why in the reason, for example "only the build uses it" or "no fixed version yet". `lint` fails on an entry in either file without a reason or an end date ([`check-exceptions.py`](../.github/scripts/check-exceptions.py)). A pull request that changes `.trivyignore.yaml` runs the image scan.

osv-scanner, gitleaks and Trivy run from their images, pinned by digest, so nothing is built on the runner.

The dependency and image scans can turn red without a change of yours: a new vulnerability was published for a package that was fine yesterday. Update the package (or Go, or the base image), or accept the finding for a month as above. Nothing updates dependencies automatically, and no scan runs on a schedule.

# Contributing

## Where this project stands

I built Marktplaats Monitor for fun and ran out of time. I no longer run it, and I don't actively maintain it. The hosted instance is shut down.

Pull requests and forks are welcome. A review may be slow, or may not happen at all. If you want to take it somewhere, fork it: that is encouraged, and the MIT license allows it.

## Before you start

The app searches Marktplaats through an unofficial endpoint that Marktplaats' robots.txt disallows. Read [the access notes](docs/ACCESS.md) before you run or change anything that sends requests to Marktplaats, and don't test against the real site more than you need to. The tests never do: they use fake servers.

## Running it locally

You need Docker with Docker Compose, and nothing else.

- [Quick start](docs/QUICK-START.md): `.env`, first start, your admin account.
- [Development and tests](docs/DEVELOPMENT.md): working with and without Docker, email on your own PC, the database tests.
- [Architecture](docs/ARCHITECTURE.md) and [Building on it](docs/BUILDING-ON-IT.md): how it is built, and where to change what.

After a change, rebuild and restart: `docker compose up -d --build --wait`.

## Tests

- Every image build runs the frontend tests, the TypeScript check, the Go unit tests and `go vet`. To run only those: `docker build --target test -t marktplaats-monitor-tests .`
- The database tests need a Postgres and a MongoDB. [Development and tests](docs/DEVELOPMENT.md#database-tests) says how to start a throwaway pair and which variables to set.
- CI runs all of it on every pull request, on GitHub's runners and without secrets, so it also runs on your fork ([CI](docs/DEVELOPMENT.md#ci)).

## What to work on

Look at the [GitHub issues](../../issues), and the labels `good first issue` and `help wanted`. [Building on it](docs/BUILDING-ON-IT.md#state-of-things) lists what works, what is half-built and the known weak spots.

## Pull requests

- Keep one pull request to one change, and say what it does and why.
- Add or change tests with the code. Say how you tested it.
- Run `gofmt` on Go code, and regenerate the database code after changing a query or a migration (`sqlc`, see [Development](docs/DEVELOPMENT.md#generated-database-code)).
- Every text a user sees goes into the Dutch and English dictionaries (`frontend/src/i18n`, `internal/i18n`), Dutch first.
- A database migration must keep working for the build before it ([migration rules](internal/db/migrations/README.md)).
- Never commit secrets, a real `.env`, or data from real sellers or accounts.

## Security problems

See [SECURITY.md](SECURITY.md).

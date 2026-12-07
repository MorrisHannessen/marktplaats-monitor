# Architecture

A React + TypeScript + Go + Postgres + MongoDB product monitor, packaged with Docker Compose. Postgres keeps what the app decides (accounts, watches, alerts, check results) and MongoDB what Marktplaats returns (listings, sellers, searches); a one-shot `migrate` step prepares both at every `docker compose up`. Two programs share one image: the **scraper** searches Marktplaats for the watches and price checks, and the **web app** serves the dashboard and its API and sends the Telegram alerts; they only meet in the databases. Docker uses Bun to install, test and build the frontend (no Node.js, npm, esbuild or Vite workflow), then embeds it in the Go executable.

To change or extend it, read [Building on it](BUILDING-ON-IT.md) next. Running it is in [Operations](OPERATIONS.md).

## Services

```mermaid
flowchart LR
  user([Browser]) --> caddy
  agent([AI agent, MCP]) --> caddy
  subgraph stack[Docker Compose]
    caddy[Caddy<br/>HTTPS, server only] --> app[app<br/>dashboard, API, MCP,<br/>Telegram and email senders]
    migrate[migrate<br/>one-shot] --> pg[(Postgres)]
    migrate --> mongo[(MongoDB)]
    app --> pg
    app --> mongo
    scraper[scraper 1-3] --> pg
    scraper --> mongo
    buyer[buyer<br/>optional profile] --> pg
    buyer --> mongo
  end
  scraper --> mp[(marktplaats.nl)]
  scraper --> openai[(OpenAI API)]
  buyer --> openai
  app --> telegram[(Telegram Bot API)]
  app --> smtp[(SMTP provider)]
  prom[Prometheus, Loki, Alloy, Grafana<br/>optional, own Compose project] -. reads metrics .-> app
```

The app, the scrapers and the buyer never call each other: they only meet in the two databases. A scraper claims work from Postgres, and the app reads what it wrote.

| Service | Compose file | What it does |
|---|---|---|
| `app` | `compose.yaml` | The web app (`marktplaats-monitor serve`): the React dashboard, the JSON API, the MCP server, and the background loops that send Telegram alerts, read the bot's updates and send email. Port 8080, on loopback. |
| `scraper`, `scraper-2`, `scraper-3` | `compose.yaml` | The same image with `marktplaats-scraper run`. The only part that calls marktplaats.nl. Each can have its own proxy; the second and third only search when there is enough work ([Scrapers and proxies](SCRAPERS.md)). |
| `migrate` | `compose.yaml` | One-shot: applies the Postgres migrations and the MongoDB setup, then exits. Also runs the admin commands (`make-admin`, `reset-password`, `prune-listings`, `forget-seller`). |
| `db-users` | `compose.yaml` | One-shot, before `migrate`: creates the scrapers' database login and sets its password. |
| `postgres`, `mongo` | `compose.yaml` | The two databases. No published ports. |
| `buyer` | `compose.yaml`, profile `buyer` | The AI buyer's worker (`marktplaats-monitor buyer`). Off by default. |
| `mailpit` | `compose.yaml`, profile `dev` | Catches email on your own PC. |
| `caddy` | `compose.prod.yaml`, profile `public` | HTTPS in front of the app on a server. |
| Prometheus, Loki, Alloy, Grafana, cloudflared | `monitoring/compose.yaml` | Optional monitoring, a Compose project of its own ([Monitoring](MONITORING.md)). |

How it is built and what runs:

- **Frontend:** React and TypeScript in `frontend/src`, retaining the existing CSS and native controls.
- **API:** Go's standard-library `net/http` and `http.ServeMux` in `internal/web/`; no Gin, Echo or Fiber. React calls the existing same-origin JSON endpoints ([HTTP API](API.md)).
- **Build:** the pinned `oven/bun:1.4.4-alpine` stage installs dependencies from `frontend/bun.lock` with `--frozen-lockfile`. Bun runs the frontend tests, executes the TypeScript checker and produces the production `internal/web/static/app.js` module with its native bundler. The Go stages run tests and vet before embedding HTML, CSS and JavaScript into the executable.
- **Runtime:** the `app` container serves React and the API on port 8080; the `scraper` container searches Marktplaats and has no port. Both run the same image (`marktplaats-monitor` and `marktplaats-scraper`). Bun, Node.js and npm are not in the runtime image. Neither container keeps data of its own: everything is in the two databases, so the web app can later run as several copies behind Caddy, and more scrapers can run next to the first ([Scrapers and proxies](SCRAPERS.md)).
- **Databases:** `postgres` (18.6) for what the app decides (users, watches, alerts) and `mongo` (9.0.4) for what Marktplaats returns (listings, sellers, searches). Neither publishes a port; only the app, the scraper and the migrate step reach them over the Compose network. Both run read-only with all capabilities dropped except the five their entrypoints need to take ownership of the data directory and switch to an unprivileged user. Each database has two accounts besides its superuser: `monitor_migrate`, which may change the schema and is used only by the `migrate` service, and `monitor_app`, which the app signs in with (in Postgres the scrapers use `monitor_scraper` instead, #137), and which can read and write data but not change the schema. Postgres has a third, `monitor_scraper` (#137), for the scrapers: it may touch only what a scraper's queries need. The app gets `DATABASE_URL`, `MONGO_URL` and `MONGO_DB` from Compose, keeps retrying each database for up to 10 seconds, then checks its schema version; if either step fails it exits with an error so Docker restarts it. Every command except `migrate`, `make-admin`, `remove-admin` and `healthcheck` needs both URLs.
- **Migrate:** the `migrate` service runs the same image with `marktplaats-monitor migrate`, then exits. It applies the Postgres migrations in `internal/db/migrations/` with goose, and creates or updates the MongoDB collections, validators and indexes, including the search TTL from `SEARCH_RETENTION_DAYS` (default 30). The app starts only after it exited successfully. To update without risking the running app, run migrate on its own first ([Updating a running stack](OPERATIONS.md#updating-a-running-stack)). Two migrate runs at once take turns (a Postgres advisory lock; the MongoDB setup is safe to repeat). The app accepts a schema newer than itself, so a rollback to an older image still starts; that is why every schema change must keep working for the previous release ([migration rules](../internal/db/migrations/README.md)).

## From a due product to a Telegram alert

A product the user follows is a **watch** in the code.

```mermaid
sequenceDiagram
  participant S as scraper
  participant PG as Postgres
  participant MP as marktplaats.nl
  participant MG as MongoDB
  participant AI as OpenAI
  participant W as app (Sender)
  participant TG as Telegram
  S->>PG: claim the watch that is due first
  S->>MP: one search request
  MP-->>S: listings
  S->>MG: save listings, sellers and the search
  S->>PG: save what this watch saw, its deals, and queue alerts
  S->>MP: a few listing and seller pages, photos
  S->>AI: scam check of new candidates (optional)
  S->>PG: save the checks, let the watch go
  W->>PG: every few seconds: pending alerts
  W->>PG: check each alert against the rules and the latest price
  W->>TG: sendMessage to the owner's chat
  W->>PG: mark the alert sent
```

1. **Due.** Each watch has an interval (`monitor.interval_seconds` in its settings). A watch that is on and whose interval passed is due. Nothing is held in memory: the schedule is the `watches` table.
2. **Claim.** A scraper's loop (`internal/scraper/scraper.go`, `Run` and `CheckDue`) claims the watch that is due first (`store.ClaimWatch`, `internal/store/claims.go`), so no two scrapers check it at once. A claim lasts at most 15 minutes if the scraper dies.
3. **Search.** `Runner.Cycle` (`internal/scraper/runner.go`) builds the search for this round (`Store.DiscoverySearch`: newest first and cheapest first take turns, see [How deals are picked](DEALS.md)) and sends one request through `marktplaats.Searcher`. Listings of sellers who objected are dropped first.
4. **Record.** `Store.RecordClaimed` (`internal/store/store.go`) saves the listings in MongoDB and, in Postgres, what this watch saw, which listings are deals, and an alert for each new listing or price drop that passes the watch's alert rules (`deals.AlertMatches`). The first check of a watch is a quiet baseline. If the settings changed during the check, nothing is saved.
5. **Scam checks.** Still holding the claim, the scraper reads a few listing and seller pages, fingerprints photos, and asks the AI for a verdict on new candidates (`internal/scraper/scam_checks.go`). The app doesn't send a watch's alerts while a scraper holds it, so a fresh alert already has its scam risk.
6. **Send.** In the app, `monitor.Sender` (`internal/monitor/sender.go`) looks every few seconds for pending alerts of watches with alerts on. It assesses the deal again with the current settings and deal rules, cancels an alert that no longer fits (a changed price, changed settings, too old), formats the rest (`notify.AlertHTML`) and sends it to the Telegram chat linked to the watch's owner. A lock in Postgres keeps two app copies from sending one alert twice.
7. **Email.** Accounts that turned email alerts on get the same deals bundled in an email (`monitor.AlertMailer`), through the outbox.

A price check from the price checker works the same way with a `search_jobs` row instead of a watch: the app queues it, a scraper claims and runs it (`Scraper.RunPriceCheck`), and the page polls for the result.

## Where data lives

| Store | Holds | Code |
|---|---|---|
| Postgres | What the app decides and owns: accounts, sessions, watches and their settings, what each watch saw (`watch_listings`, `watch_deals`), alerts, the email outbox, Telegram chats and link codes, MCP keys and OAuth clients and tokens, the deal rules, scam checks (`ai_checks`, `photo_checks`, `listing_photos`), AI spending, scrapers' state, price checks (`search_jobs`), sealed credentials, and everything of the AI buyer (`negotiations`, `approvals`, `buyer_actions`, ...). | Migrations in `internal/db/migrations`, queries in `internal/db/queries`, used through `internal/store`. |
| MongoDB | What Marktplaats returns: `listings` (one document per listing, shared by all watches, with a price history), `sellers` (with the profile page) and `searches` (what each search asked and returned, kept 30 days). | `internal/products` |
| `.env` | The app key, the scrapers' key, the database passwords, the SMTP password. Never in a database. | [The app key](OPERATIONS.md#the-app-key) |
| The browser | Small conveniences only, such as which listings were new since the last visit. | `frontend/src` |

Credentials the app must use again (the Telegram bot token, the OpenAI key, the Marktplaats tokens and session) are sealed in Postgres with the app key (`internal/secrets`). Session tokens, MCP keys and reset links are stored as hashes. The containers keep no files of their own.

## Database accounts

On first start, `config/postgres-init/01-roles.sql` creates two Postgres roles, neither a superuser, and `02-scraper.sql` a third, `monitor_scraper`, which the scrapers sign in as (#137); the web app, the buyer and the other services use `monitor_app`. An existing volume gets that one from the one-shot `db-users` service, which runs the same script as the superuser before every `migrate` and sets its password. Migration 00031 grants it exactly the tables, columns and the goose version table a scraper uses, with no default privileges, so a new table stays closed to it; `TestScraperPrivileges` holds the list, and `TestScraperCantReadSecrets` checks that the session, the credentials and the accounts stay out of reach: of `users` it sees only the id and whether an account is blocked or deleted. A row-level policy on `ai_usage` limits it to the scam check's spending. `monitor_migrate` owns the `monitor` database, so goose can create tables there. `monitor_app` gets `SELECT`, `INSERT`, `UPDATE` and `DELETE` on every table `monitor_migrate` creates in `public`, plus read access to the goose version table, but cannot create, alter, truncate or drop anything. `config/mongo-init/01-users.js` creates two MongoDB users limited to the `monitor` database: `monitor_migrate` (`readWrite` and `dbAdmin`) and `monitor_app`, which can find, insert and update `listings`, `sellers` and `searches`, and read `schema_info`, but cannot delete documents or change collections. The scrapers use `monitor_app` there too: MongoDB holds only what Marktplaats shows.

## Project layout

- `cmd/web/`: the web app: `serve` and the one-shot commands (`migrate`, `healthcheck`, `status`, `config`, `resume`, `reset-password`, …). The image installs it as `marktplaats-monitor`.
- `cmd/buyer-sim/`: compares two result files of the AI buyer's fake-seller tests.
- `cmd/mail-templates/`: copies the app's emails to an email provider's template list, to look at; nothing the app needs.
- `cmd/scraper/`: the scraper: `run` (the service), the one-shot `once` and `search`, and `healthcheck` for Docker. The image installs it as `marktplaats-scraper`.
- `internal/marktplaats/`: the Marktplaats client: search, listing and seller pages, photos, and the search settings.
- `internal/config/`: the settings of a watch, as in `config/config.json`, and their validation.
- `internal/deals/`: deal classification and comparisons, and the price check.
- `internal/scam/`: scam signals, photo fingerprints, and the AI judge, on top of `internal/ai`.
- `internal/ai/`: OpenAI's Responses API with an admin's key, and the daily budget per purpose: each call reserves what it can cost before it goes out, and settles OpenAI's real usage after.
- `internal/notify/`: Telegram and the alert format.
- `internal/store/`: the app's data on top of `internal/db` and `internal/products`: watches and what each saw, deals, alerts, checks, accounts and connections, and the AI buyer's negotiations.
- `internal/buyer/`: the AI buyer's rules that need no database: the states of a negotiation and the moves between them, the step an agent takes, and its questions to the user ([The AI buyer](BUYER.md)).
  - `internal/buyer/guard/`: the AI buyer's guards (#78): every proposal of the model is checked in Go, and what breaks a rule becomes a question to the user. Its detectors are its own, apart from `detect`, so the fake sellers' checks test them.
  - `internal/buyer/llm/`: the AI buyer's model: the request with its tools, the one tool call it answers with, the gate before a call, and the `Agent` the `buyer` service runs.
  - `internal/buyer/agent/`: the seam an agent plugs into: `Agent`, the `Situation` it decides on, its `Decision`, and `Runner.RunStep`, the one loop around a step.
  - `internal/buyer/detect/`: finds phone numbers, addresses, IBANs, ways to pay or talk outside Marktplaats, and offered amounts in a message.
  - `internal/buyer/fakemp/` and `internal/buyer/sim/`: a fake Marktplaats and the fake sellers the buyer is tested against (#84); `cmd/buyer-sim` compares two runs.
  - `internal/buyer/sender/`: the AI buyer's actions on Marktplaats as the user (#75): one at a time per account, never twice, stopping on a gone, blocked or challenged session; and the inbox reader ([The sender](BUYER.md#the-sender-75)).
- `internal/marktplaats/session/`: the signed-in client: the `Session` #74 fills in, and the chats, messages and bids over it ([A signed-in Marktplaats session](BUYER-SESSION.md)).
- `internal/monitor/`: the watches as the web app manages them: the settings, status and "check now" of each watch (`Manager`), all watches together (`Fleet`), the `Sender` that delivers the queued alerts to each owner's chat, and the loop that reads the bot's updates (`telegram_updates.go`). It keeps nothing in memory.
- `internal/scraper/`: the scraper: it claims due watches and price checks from Postgres (`Scraper`), and runs one check of a watch (`Runner`): the search, the listings and alerts, then the seller, photo and AI checks.
- `internal/mail/`: the emails the app sends (password reset and "password changed", in both languages) and the SMTP client that hands them to the provider.
- `internal/outbox/`: the loop in the web app that sends what requests put in the `emails` table, one web copy at a time.
- `internal/web/`: the HTTP routes, sign-in, password reset and accounts, and the app shell (`shell.html`) for each page in both languages (`pages.go`).
- `internal/i18n/`: every text the server shows a user, in Dutch and English, as pairs per part of the app (`texts_*.go`), and the language of a request. See [Languages](#languages).
- `internal/secrets/`: sealing with the app key (AES-256-GCM, each value tied to the place it is stored), the MAC for six-digit codes, and the scrapers' own key.
- `internal/metrics/`: `/metrics` for Prometheus, on its own listener. Most values are read from Postgres when asked.
- `internal/clientfetch/`: a counter of refused OAuth client document fetches, for `/metrics`.
- `internal/testkit/`: a fresh Postgres and MongoDB database for each test.
- `internal/products/`: the MongoDB store for what Marktplaats returns: `listings` (one document per item, shared by all watches, with a price history of up to 100 changes and the listing-page `details`), `sellers` (with the seller-page `profile`), both deleted 90 days after a search last returned them by the `prune-listings` command, or a year when they belong to a saved deal (`retention.go`), and `searches` (what each search asked and which listings it returned, removed after `SEARCH_RETENTION_DAYS` by a TTL index). Each collection has a schema validator. `EnsureSchema` (run by migrate) creates or updates collections, validators and indexes; `CheckSchema` (run by the app) only reads the setup version in `schema_info`. A migrate run of an older image never reverts a newer one's validators.
- `internal/db/`: the Postgres goose migrations, the version check, and the queries: SQL in `internal/db/queries/`, from which [sqlc](https://sqlc.dev) generates the typed Go functions next to it (`*.sql.go`, `models.go`, `queries.go`; see [Development](DEVELOPMENT.md#generated-database-code)).
- `internal/web/static/`: HTML, CSS and the generated React bundle embedded by Go. These assets stay below the Go package because `go:embed` cannot include a parent directory.
- `frontend/`: React/TypeScript source, frontend tests, Bun lockfile and build script.
- `config/`: `config.json` holds the settings the scraper's `search` command uses without `-watch`; no product is made from it. `config/postgres-init/` and `config/mongo-init/` hold the database first-start scripts, which create the `monitor_migrate`, `monitor_app` and `monitor_scraper` accounts.
- `caddy/`: the Caddyfile for HTTPS on a server (`compose.prod.yaml`).
- `monitoring/`: the optional monitoring stack: Prometheus, Loki, Alloy and Grafana with its dashboard and alert rules ([Monitoring](MONITORING.md)).
- `scripts/logo/`: draws the logo and the icons into `internal/web/static/assets`.
- `docs/`: these guides.
- Root: the Dockerfile, the Compose files, the Go module files, `sqlc.yaml` and the settings of the checks in CI.

## The frontend

One React app in `frontend/src`, bundled by Bun into `internal/web/static/app.js` and embedded in the Go binary. There is no router library and no state library.

- **`main.tsx`** mounts **`App.tsx`**, which holds the session, the dashboard data and which page is open, and polls the API.
- **Pages with an address** (the homepage, sign-up, log-in, the account pages, the legal pages, `/ai-agents`) are in `router.ts`, with their English paths. The Go server serves the same shell on each (`appPages` in `internal/web/pages.go`); both tables must match.
- **Pages of the signed-in app** (Dashboard, Producten, a product's page, Prijschecker, Onderhandelingen, and for admins Gebruikers, Scrapers, Dealregels and the connections) have no address of their own: they are the `Page` type and the `destinations` list in `App.tsx`.
- **One file per screen**, for example `Overview.tsx` (the dashboard), `Product.tsx`, `Editor.tsx` (a product's settings), `PriceChecker.tsx`, `RiskCard.tsx` (the scam card), `Landing.tsx` (the homepage) and `Onboarding.tsx` (sign-up, log-in and the connect page).
- **`api.ts`** is the one way to the server: it adds the CSRF token and the page's language. **`types.ts`** has the shapes the API returns.
- **`i18n/`** has every text, Dutch and English, one file per screen ([Languages](#languages)).
- **Styles** are one hand-written stylesheet, `internal/web/static/style.css`. The look is described in [Design](DESIGN.md).
- **Tests** are in `frontend/tests/app.test.tsx`: the app rendered in jsdom against a fake API.

## Accounts and sessions

- **Accounts** are an email and a password (PBKDF2, 600,000 rounds), confirmed with a six-digit code by email. An account is a normal user (one product at a time) or an admin (no limit, plus the shared connections and the admin pages). Only a command on the server changes a role ([Roles](OPERATIONS.md#roles)).
- **A session** is a random token in the HttpOnly cookie `mp_session`; Postgres keeps only its hash (`sessions`), so any copy of the web app accepts it. It lasts a year, and an account has at most 20. Every write needs the `X-CSRF-Token` header that belongs to the session ([HTTP API](API.md)).
- **Every route has an access level**: open, signed in, or admin (`rt.open`, `rt.user`, `rt.admin` in `internal/web`). A route registered without one is refused, and a test lists the open ones.
- **Sensitive steps** (making an MCP key, letting an app in, linking Telegram) need the session to have proved it is the owner in the last 10 minutes: a sign-in, the password, or an emailed code (`internal/store/reauth.go`).
- **Limits** on sign-in, sign-up, codes and email are per IP address, per network and in total, and live in Postgres (`internal/store/code_signin.go`, `signups.go`, `mail_budget.go`, `hash_limit.go`).
- The code is in `internal/web/auth.go`, `signup.go`, `code_signin.go`, `password_reset.go` and `account_routes.go`, on top of `internal/store/accounts.go` and `account_page.go`.

## The MCP server

`/mcp` in the web app (`internal/web/mcp.go` and `mcp_tools.go`) lets an AI agent do what a user does on the dashboard: follow products, read deals, check a price, set alerts ([AI agents](MCP.md)).

- **Tools** are registered in `newMCPServer`. Each tool calls the app's own HTTP routes in-process as the account (`mcpTools.call`), so a tool can do nothing the API wouldn't allow, and limits and roles apply as on the dashboard.
- **Signing in** is either OAuth (`internal/web/oauth.go`: dynamic client registration, the consent page at `/oauth/authorize`, tokens in Postgres as hashes), which Claude and ChatGPT use, or a key that starts with `mm_`, made on the account's connect page (`internal/store/agent_access.go`).
- **Agents can sign a user up** with only an email address and the code from the mail (`/agent/sign-up`, `/agent/confirm`).
- `/llms.txt` and `/ai-agents.md` describe all this to agents (`internal/web/llms.go`, `agents_page.go`).

## The scam check and the AI

Every deal and alert gets a scam risk ([Scam warnings](SCAM.md)).

- **Rules first.** `scam.AssessScam` (`internal/scam/scam.go`) scores a listing from fixed signals: the text, the price against the market, the seller's profile (age, reviews, what Marktplaats verified), and whether the same photo is used by another seller (`photo_hash.go`, a 64-bit fingerprint; the photos are not kept).
- **Then the AI, if an admin pasted an OpenAI key.** The scraper sends the listing, the seller, the rule signals, up to 3 photos and some similar listings to OpenAI's Responses API (`internal/scam/judge.go`, `ai_check.go`, on `internal/ai`). The verdict is stored once per listing (`ai_checks`) and shared by everyone who sees it. Without a key, when paused, or over budget, the rule score stands.
- **A daily budget in dollars** (`internal/ai/budget.go`): each call reserves what it can cost before it goes out and settles the real usage after. The scam check and the AI buyer have separate budgets.
- **The scrapers hold no app key.** They read their own sealed copy of the OpenAI key with `SCRAPER_ENCRYPTION_KEY`, because they parse pages that sellers control.

## The AI buyer

The newest and least finished part: an agent that messages a seller, bids and plans a pickup inside limits the user sets per product. Start with [The AI buyer](BUYER.md), then [the threat model](BUYER-THREATS.md) and [the session research](BUYER-SESSION.md).

What exists, with tests:

- **The record** of a negotiation, its states and the allowed moves (`internal/buyer/states.go`, `internal/store/negotiations.go`).
- **The limits per product** (Koopregels: `internal/config/buy_rules.go`, `frontend/src/BuyRules.tsx`), and switches and caps per account and for everyone (`internal/store/buyer_limits.go`).
- **The agent**: one model call per step, answered with one tool call, and guards in Go that turn anything outside the rules into a question to the user (`internal/buyer/llm`, `internal/buyer/guard`, `internal/buyer/agent`). It runs as the `buyer` service.
- **Questions and answers** in Telegram with buttons, and on the dashboard's Onderhandelingen page (`internal/monitor/buyer_telegram.go`, `frontend/src/Negotiations.tsx`).
- **The sender and the inbox reader** that act on Marktplaats as the user (`internal/buyer/sender`), and the signed-in client (`internal/marktplaats/session`).
- **The pickup** (`internal/buyer/pickup.go`, `internal/store/pickup.go`).
- **A fake Marktplaats and scripted fake sellers** to test all of it without the network (`internal/buyer/fakemp`, `internal/buyer/sim`).

How far it got: it has only ever run against the fake Marktplaats. Nothing in the app connects a real Marktplaats session yet: the store can keep one (`Store.ConnectSession`), but no route or page calls it, and the web server hands the sender no sessions (`NoSessions` in `cmd/web/main.go`). So with every switch on, the sender still finds no session and sends nothing. Ordering and paying through Marktplaats ("Direct kopen") are researched in [BUYER-SESSION.md](BUYER-SESSION.md), not built. It is for admins only and off by default (`BUYER_AGENT`, `BUYER_SEND_ENABLED`, `MARKTPLAATS_SESSION_LIVE`).

The older **message drafts** ([Messaging](MESSAGING.md)) are a separate, simpler feature: the app writes a first message and the user sends it.

## Languages

The app is written in Dutch and English (#29). Dutch is the default.

- **Addresses:** Dutch pages live at the root (`/`, `/starten`, `/account-maken`, `/inloggen`, `/koppelen`, `/tips-tegen-oplichting`, `/contact`, `/privacy`, `/voorwaarden`, `/wachtwoord-vergeten`, `/nieuw-wachtwoord`, `/account`, `/account-verwijderd`, `/e-mail-bevestigen`, `/e-mail-terugzetten`), English ones under `/en/` (`/en/`, `/en/start`, `/en/sign-up`, `/en/log-in`, `/en/connect`, `/en/scam-tips`, `/en/contact`, `/en/privacy`, `/en/terms`, and the English paths of the rest in the same table). Any other address outside `/api/` gets the shell with status 404, without `canonical` or `hreflang`, and the app shows its 404 page; an unknown `/api/` route gets a JSON 404. `internal/web/pages.go` and `frontend/src/router.ts` hold the same table. The shell has `lang`, `canonical` and `hreflang` links for both.
- **Picking one:** a Dutch page redirects (302) to its English page when the `lang` cookie says `en`, or, without the cookie, when the browser's `Accept-Language` prefers English. An `/en/` page never redirects. The NL · EN switch sets the cookie and, signed in, saves the account's language (`users.language`; `PUT /api/account/language`). Signing in opens the account's language.
- **The frontend** reads every text from the dictionaries in `frontend/src/i18n/`, one section per screen, Dutch first: `const en: typeof nl` makes a missing key a type error. Components use `useT()`, and `useFormat()` for dates and amounts. They name pages by their Dutch path; `go()` and `linkTo()` add `/en/`. `bun run check:i18n` (in CI) fails on visible text outside the dictionaries.
- **The server** answers in the request's language: `api.ts` sends the page's language as `Accept-Language`, and a signed-in request without that header gets the account's language (`i18n.FromRequest`). Errors a user can see are `*i18n.Error` values (a key and values), translated when `apiError` writes them, with the key as `code`. Messages that are stored and shown later (why a check failed, a price check failure, why a draft was cancelled) are kept as keys and translated when read (`store.NoteOf`/`NoteText`). Deals, scam reasons and the price checker's labels are filled in for whoever reads them: the scam rules fire by key (`scam.reason.<key>`, `scam.flag.<key>`), and each range of the price checker has a `kind` next to its label.
- **Telegram alerts** use the language of the account the watch belongs to (`Store.WatchLanguage`).
- **The AI scam check writes English** in both languages: its result is stored once per listing and shared by everyone who sees it. Only the headings around its text are translated.

## Persistence and reliability

- Each listing is stored once in MongoDB, shared by every watch that finds it, with the listing exactly as the search returned it, its photo links and a short price history. Postgres keeps per watch when it was first and last seen, the price and distance that watch saw, and its alerts. No phone-field extraction and no images are stored, only their links.
- A durable outbox per watch separates ID deduplication from delivery. A failed notification remains pending even when the product already exists.
- Before sending, queued alerts are checked against the current configured rules and latest stored product; stale alerts, changed prices and jobs from an old search are cancelled. This is not a fresh availability check against the seller's page.
- Price-drop alert IDs are unique per product/price. The price reference is the first observed price or the last queued alert price, so small reductions can accumulate to the configured minimum.
- The web app sends the alerts every few seconds and locks each alert in Postgres while it sends it, so several web copies never send one twice. Delivery is at least once: a timeout after Telegram accepted a message or a crash before saving the sent flag can produce a duplicate. Each alert goes to the chat of the account that owns the product. Each chat gets one alert per pass, at most one a second, with 25 a second in total, and a chat's products take turns; after 20 turns the sender reads again what's waiting.
- A refusal from Telegram stays with the chat it's about: a 403 counts as the user blocking the bot, a 429 makes that chat wait as long as Telegram asks, and a 400 makes it wait 5 minutes. A 401, a 5xx or no connection says nothing about one chat, so everyone pauses for at least 5 minutes.
- One web copy at a time reads the bot's updates with long polling, under its own Postgres lock. It stores the offset in the same transaction as what the update changed. See [Telegram alerts](TELEGRAM.md).
- Network/server failures use increasing delays and respect `Retry-After`, including HTTP dates and Telegram retry values. A scraper claims a watch in Postgres for one check, so CLI and service scrapers never check it at once. A hard-killed scraper keeps the watch for up to 15 minutes; orderly shutdown lets it go.
- Each scraper's request gate and source block, the watch claims and the Telegram backoff protect all watches, including CLI checks. Source blocks are stored across restarts. The app does not rotate proxies or identities (each scraper uses the one proxy it is given, or none), extract mobile-app credentials, follow login redirects or solve CAPTCHAs. Only the AI buyer acts as a signed-in user, through the account's own session ([A signed-in Marktplaats session](BUYER-SESSION.md#keeping-a-session)); the scrapers never use it.

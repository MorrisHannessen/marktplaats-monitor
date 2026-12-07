# Building on it

A guide for someone who forks Marktplaats Monitor and wants to change it. Read [Architecture](ARCHITECTURE.md) first for how the parts fit, and [Development and tests](DEVELOPMENT.md) for how to run and test.

A few words used below: a **watch** is a product someone follows, a **deal** is a listing a watch kept, and an **alert** is a message about one.

## State of things

**Works well**

- Following products: the scrapers, the shared request gate, cooldowns and stop reasons, several scrapers with proxies.
- Telegram alerts per account, with linking by a link or QR code, and alerts by email.
- Accounts: sign-up with a code, password reset, the account page, roles, the admin's Gebruikers page, Dutch and English.
- The scam check, with rules alone or with an OpenAI key, inside a daily budget.
- The price checker.
- The MCP server, with OAuth for Claude and ChatGPT and keys for other agents.
- The admin pages Scrapers and Dealregels, where deal rules can be tried on real data before saving.
- Tests: the Go and frontend suites are broad and run in CI without secrets.

**Half-built**

- **The AI buyer.** The negotiation record, the limits, the agent with its guards, the Telegram questions, the dashboard page and the sender all exist and are tested against a fake Marktplaats. It has never talked to the real site: nothing connects a real Marktplaats session yet, and the web app gives the sender none (`NoSessions` in `cmd/web/main.go`). See [The AI buyer](ARCHITECTURE.md#the-ai-buyer) and the open items in [the threat model](BUYER-THREATS.md).
- **Negotiations on the dashboard** (`frontend/src/Negotiations.tsx`) and the buy rules (`BuyRules.tsx`) are for admins only, and only useful once the buyer can act.
- **The pickup** after a deal is planned in Telegram and stored, with the same limitation.
- **Ordering and paying** through Marktplaats is researched ([BUYER-SESSION.md](BUYER-SESSION.md)), not built.
- **Message drafts** ([Messaging](MESSAGING.md)): the app writes a first message for the user to copy and send. It never sends one itself, and the AI buyer was meant to replace them.
- **Wiping a deleted account** after its 30 days is not automatic ([Deleted accounts](OPERATIONS.md#deleted-accounts)).
- **Backups** and a deploy step are not in this repository.

**Known weak spots**

- **It finds few deals.** A "good deal" needs a market price: the median of at least 5 other listings in the last 7 days that match on version, edition, storage, condition and extras, as the seller words them (`AssessDeals` in `internal/deals/deals.go`, the defaults in `internal/config/deal_rules.go`). Sellers word things differently, so those groups rarely fill up, and without a median nothing is called a good deal. What still works then is the price ceiling: a listing at or under the user's max. The Dealregels page has a looser comparison (`compare: model`) and a lower minimum, and shows what each setting would have found. This is the first thing to improve.
- **The model knowledge is about game consoles** (PlayStation, Xbox, Switch). Other products only get the general product and accessory checks (`internal/deals/product_match.go`).
- **One search request per check** over a rotating window (newest, cheapest) can miss listings ([How deals are picked](DEALS.md)).
- **The search endpoint is unofficial** and can change or refuse at any time ([Access notes](ACCESS.md)). Without proxies every scraper searches from the server's own address.
- **The legal pages and a few texts still describe the author's hosted service**: its contact address, providers and domain (`frontend/src/facts.ts`, `frontend/src/i18n/site.tsx`, `frontend/src/i18n/agents.ts`, `internal/web/agents_page.go`, `internal/mail/examples.go`). Change them before other people use your instance.
- **`frontend/src/App.tsx` and `frontend/tests/app.test.tsx` are very large files.** So is `internal/web/static/style.css`.
- Some code comments point at sketches under `.impeccable/mockups/`. Those were never published; ignore the paths.

## If you want to change X, look at Y

| To change | Look at |
|---|---|
| How Marktplaats is searched, and what a listing is | `internal/marktplaats/search.go` (`Searcher`, `Product`, `SearchConfig`) |
| Listing pages, seller pages, photos | `internal/marktplaats/seller_check.go`, `photos.go` |
| A scraper's loop, claims and waits | `internal/scraper/scraper.go`, `runner.go`, `internal/store/claims.go`, `scraper_duty.go` |
| Which search window a check uses | `Store.DiscoverySearch` in `internal/store`, [DEALS.md](DEALS.md) |
| What counts as the right product, eligible, a good deal | `internal/deals/deals.go`, `rules.go`, `product_match.go` |
| The deal rules an admin can set | `internal/config/deal_rules.go`, `internal/store/deal_rules.go`, `internal/web/deal_rules_routes.go`, `frontend/src/DealRules.tsx` |
| The price checker | `internal/deals/price_check.go`, `Scraper.RunPriceCheck`, `internal/web/price_check.go`, `frontend/src/PriceChecker.tsx` |
| A watch's settings and their validation | `internal/config/config.go`, `notifications.go`, [SETTINGS.md](SETTINGS.md), `frontend/src/Editor.tsx`, `fields.ts` |
| When an alert is queued | `Store.RecordClaimed` in `internal/store/store.go`, `deals.AlertMatches` |
| How an alert is sent and what it says | `internal/monitor/sender.go`, `internal/notify/alert_format.go`, `telegram.go` |
| The Telegram bot: linking, buttons, updates | `internal/monitor/telegram_updates.go`, `internal/store/telegram_chats.go`, `internal/web/telegram_routes.go`, [TELEGRAM.md](TELEGRAM.md) |
| Emails and how they are sent | `internal/mail`, `internal/outbox`, `internal/store/outbox.go`, `mail_budget.go` |
| Scam rules | `internal/scam/scam.go`; the AI prompt and its answer: `judge.go`, `ai_check.go`; [SCAM.md](SCAM.md) |
| OpenAI calls, models, prices, budgets | `internal/ai` |
| Sign-up, sign-in, sessions, limits | `internal/web/auth.go`, `signup.go`, `code_signin.go`, `internal/store/accounts.go`, `signups.go` |
| An API route | a `register...Routes` function in `internal/web`, listed in `appRoutes` in `server.go`; [API.md](API.md) |
| The MCP tools | `internal/web/mcp_tools.go`; signing in: `mcp.go`, `oauth.go`; [MCP.md](MCP.md) |
| The Postgres schema and queries | `internal/db/migrations`, `internal/db/queries`, then `internal/store` |
| The MongoDB collections | `internal/products/products.go` (validators and indexes), `listings.go`, `sellers.go`, `searches.go` |
| How long things are kept | `internal/products/retention.go`, `internal/store/sellers.go`, `negotiation_retention.go` |
| A page of the signed-in app | `frontend/src/App.tsx` and one file per page in `frontend/src` |
| The homepage and the sign-up pages | `frontend/src/Landing.tsx`, `Onboarding.tsx`, `router.ts`, `internal/web/pages.go` |
| Any text a user sees | `frontend/src/i18n/*.ts` (the page) and `internal/i18n/texts_*.go` (the server, Telegram, email) |
| The look | `internal/web/static/style.css`, [DESIGN.md](DESIGN.md) |
| The AI buyer | `internal/buyer` and its subpackages, `internal/store/negotiations.go`, `cmd/web/buyer.go`, [BUYER.md](BUYER.md) |
| Metrics and alert rules for the server | `internal/metrics`, `internal/store/metrics.go`, `monitoring/grafana/provisioning/alerting/rules.yaml` |
| Services, ports, environment | `compose.yaml`, `compose.prod.yaml`, `.env.example`, `Dockerfile`, `caddy/Caddyfile` |
| The admin commands (`make-admin`, `prune-listings`, ...) | `cmd/web/main.go` |

## Rules of the house

These hold everywhere, and CI checks most of them.

- **Texts are never written in a component or a handler.** They go into the dictionaries, Dutch first, then English. `bun run check:i18n` fails on text outside them, and a Go test on a key that doesn't exist.
- **Every API route has an access level** (`rt.open`, `rt.user`, `rt.admin`), and a test lists the open ones.
- **Postgres is reached through `internal/store`** and the generated queries in `internal/db`, not with SQL in a handler. After changing a query or a migration, regenerate with sqlc.
- **A schema change must keep working for the build before it** ([migration rules](../internal/db/migrations/README.md)).
- **Only the scrapers call marktplaats.nl**, and they have their own, narrow database login. A new table a scraper uses needs an explicit grant.
- **Secrets the app must use again are sealed** (`internal/secrets`); secrets it only compares are hashed. Nothing secret goes into a log.
- **Money is whole cents** in `int64`. No floating point.
- **Tests don't use the network.** Marktplaats, Telegram, OpenAI and SMTP are fake servers in the tests.

Where a mistake costs most, so review these with extra care: signing in and accounts (`internal/web/auth*.go`, `signup*.go`, `code_signin*.go`, `password_reset*.go`), MCP and OAuth (`mcp*.go`, `oauth*.go`), the secrets and keys (`internal/secrets`, `internal/store/secrets.go`), the database grants (`config/postgres-init`, `config/mongo-init`, migrations that grant), what sellers write ending up in a page, a Telegram message, an email or a prompt, and everything of the AI buyer, which can spend money.

## Walk-throughs

### Add a deal rule

The deal rules are one JSON value (the newest row of `deal_rules`), read over the defaults, so a new rule needs no migration.

1. Add the field to `DealRules` in `internal/config/deal_rules.go`, with its default in `DefaultDealRules` and its limits in `Validate`. The default must behave as the app did before, so stored rules without the field keep their meaning.
2. Use it where deals are judged: `AssessDeals` or `classify` in `internal/deals/deals.go`, or a helper in `rules.go`. `TryRules` in `trial.go` runs the same code for the Dealregels page, so the trial follows by itself.
3. Add the error text for a refused value to `internal/i18n/texts_rules.go`.
4. Show it on the page: the field in `DealRules` in `frontend/src/types.ts`, a key in `ruleKeys` and a row in `frontend/src/DealRules.tsx`, and its label in `frontend/src/i18n/dealRules.ts`.
5. Tests: `internal/config/deal_rules_test.go`, `internal/deals/rules_test.go` and `rules_defaults_test.go` (which checks the default word lists), and the Dealregels tests in `frontend/tests/app.test.tsx`.
6. Describe it in [DEALS.md](DEALS.md).

### Add an alert channel next to Telegram

Email alerts are the example to copy: they were added next to Telegram later.

- **The scrapers don't know about channels.** They queue rows in `alerts`; the app delivers them. A new channel is a new sender in the app, not a change to the scrapers.
- **Telegram's path** is `monitor.Sender` (`internal/monitor/sender.go`). It checks each alert against the current settings and price, formats it with `notify.AlertHTML`, and sends it through a `notify.Notifier` (one method, `Send(ctx, text)`). The pacing, and what a 403 or a 429 means, are Telegram's.
- **Email's path** is `monitor.AlertMailer` (`internal/monitor/alert_mail.go`) with `internal/store/alert_email.go`: an account-level switch, a loop of its own, and its own record of what it already sent (migration `00019_email_alerts.sql`). Its routes are `internal/web/alert_routes.go`, and the MCP tool is `set_alerts`.

For a new channel (a webhook, ntfy, Discord):

1. Decide where its address lives: per account, like the email switch, or shared, like the Telegram bot token (which is sealed, see `internal/store/secrets.go`). Add a migration and queries for it.
2. Write the sender as a loop like `AlertMailer`: take the alerts not yet sent on this channel, check them as `Sender` does (`assessAlerted`, `alertGone`), format, send, and record it. Take a Postgres lock like the other loops, so two app copies don't both send.
3. Start the loop in `serve` in `cmd/web/main.go`, next to `sender.Run` and `alertMail.Run`.
4. Add the routes and the setting's place in the page (`frontend/src/TelegramCard.tsx` and `Telegram.tsx` show how Telegram does it), with texts in both languages.
5. If it calls a URL a user typed, guard against requests to internal addresses. `internal/web/oauth.go` does this for OAuth client documents.

### Add an MCP tool

1. Make sure the API can already do it. A tool calls the app's own routes as the account (`t.call(ctx, account, "GET", "/api/...", body, &out)`), so add the route first if it is missing.
2. In `internal/web/mcp_tools.go`: an input struct with `json` and `jsonschema` tags, a method on `mcpTools` that returns what the agent should read, and an `addTool` line in `newMCPServer` with a name, a title, the right annotations (read-only or not) and a description written for a model. `telegramStatus` is the smallest example.
3. Never return secrets, and remember that listing text is written by sellers: the tools that return it carry the `sellerText` annotations.
4. Test it in `internal/web/mcp_test.go`, and list it in [MCP.md](MCP.md). If agents should know when to use it, add a line to the server's instructions (`mcpInstructions`) and to `internal/web/llms.go`.

### Add a page to the signed-in app

The signed-in app's pages are not URL routes; they are a value in `App.tsx`.

1. Write the page as a component in its own file in `frontend/src`, taking `api` and what it needs as props. `Scrapers.tsx` is a compact example.
2. In `frontend/src/App.tsx`: add its id to the `Page` type, an entry with an icon path to `destinations` (that puts it in the sidebar and the phone's menu), to `adminPages` if only admins may see it, and a branch where the pages are rendered (search for `page === 'scrapers'`).
3. Add its name to `nav`, and its title and subtitle, in `frontend/src/i18n/app.ts`, and its own texts in a new file under `frontend/src/i18n/`, added to `index.ts`. Dutch first; `const en: typeof nl` makes a missing English key a type error.
4. Add the data it needs: a route in `internal/web` (a new `registerXRoutes` called from `appRoutes` in `server.go`, with `rt.user` or `rt.admin`), the shape in `frontend/src/types.ts`, and a line in [API.md](API.md).
5. Styles go into `internal/web/static/style.css`, with the spacing tokens ([DESIGN.md](DESIGN.md)); `bun run check:spacing` checks them.
6. Test it in `frontend/tests/app.test.tsx`, where the fake API needs the new route too.

A page with its own address (like `/contact`) is different: add it to `routes` and the `english` table in `frontend/src/router.ts`, and to `appPages` in `internal/web/pages.go`, which must hold the same paths, then render it from `Pages.tsx` or `Onboarding.tsx`.

### Add a database migration

1. Add `internal/db/migrations/NNNNN_what_it_does.sql` with the next number, in goose's format (`-- +goose Up`, `-- +goose Down`). Never edit a merged one. Read the [migration rules](../internal/db/migrations/README.md): the change must work for the build before it, so dropping or tightening is spread over two releases.
2. Add or change the queries in `internal/db/queries/*.sql` (sqlc's `-- name: X :one` comments).
3. Regenerate the Go code, and commit it:

   ```sh
   docker run --rm -v "${PWD}:/src" -w /src sqlc/sqlc:1.31.1 generate
   ```

4. Use the new functions from `internal/store`, not from handlers.
5. The app's login gets rights on a new table by itself. The scrapers' login does not: if a scraper reads or writes it, grant that in the migration and add it to `TestScraperPrivileges`.
6. `docker compose up -d --build` runs `migrate` before the app starts. CI fails when the generated code is out of date.

MongoDB has no migration files: the collections, validators and indexes are code in `internal/products/products.go`, applied by the same `migrate` step (`EnsureSchema`).

### Support another marketplace

Nothing in the app is built for a second source, so this is the largest change. What helps: only the scrapers talk to Marktplaats, and they do it through two small interfaces.

**The seams**

- `marktplaats.Searcher` (`internal/marktplaats/search.go`): one method, `Search(ctx, SearchConfig) (SearchResult, error)`. The scraper only knows this interface (`Runner.Searcher`).
- `marktplaats.ListingInspector` (`seller_check.go`): `CheckListing`, `CheckSeller` and `Photo`, for the scam check. It is optional: without one the seller checks are off.
- Both are made in one place, `cmd/scraper/main.go`. The tests use fakes for both.

**What is Marktplaats-specific**

- `marktplaats.Product` is the listing type the whole app passes around: `internal/deals`, `internal/scam`, `internal/store`, `internal/notify` and the API all use it. Its fields follow Marktplaats: the price types (`FIXED`, `MIN_BID`, `FAST_BID`, ...), reserved and promoted flags, a numeric seller ID, what Marktplaats verified about a seller.
- `marktplaats.SearchConfig` and the settings in `internal/config` carry Marktplaats' category and attribute IDs, its sort options, a postcode and a distance, and `extra_params` for its query string.
- Listings are stored under Marktplaats' own listing ID, in MongoDB and in Postgres. There is no "source" field anywhere, so two marketplaces could collide on an ID.
- The deal rules assume Dutch listings: the word lists for wanted ads, damage and rental in `DefaultDealRules`, the bid types, and the console knowledge in `internal/deals`.
- The scam rules read Marktplaats' seller profile.
- `forget-seller` parses marktplaats.nl links (`internal/store/sellers.go`).
- The texts, the homepage and the legal pages name Marktplaats throughout, and so does the Go module's name.
- The AI buyer, the session client and the message drafts are about Marktplaats only. Leave them out of a first version.

**A workable order**

1. Write a second `Searcher` (and, later, a `ListingInspector`) that maps the other site's results onto `marktplaats.Product`, with a prefix on the ID so it can't collide. Map its price kinds onto `FIXED` and leave bids out at first.
2. Add a source to a watch's settings (`internal/config/config.go`) and pick the searcher by it where the scraper builds its `Runner` (`cmd/scraper/main.go`, `internal/scraper/scraper.go`). Each source should get its own request gate and stop state: today a refusal from Marktplaats stops the whole scraper.
3. Go through `internal/deals` with real listings from the new site, using the Dealregels page's trial to see what the rules make of them. Expect to move the word lists per language.
4. Then the page: the source in the editor, the texts, and links that assume marktplaats.nl (`grep -rn "marktplaats.nl" internal frontend/src`).

Renaming the `marktplaats` package to something neutral is cosmetic; do it last or not at all. Read the other site's terms and robots.txt first, as [the access notes](ACCESS.md) do for Marktplaats.

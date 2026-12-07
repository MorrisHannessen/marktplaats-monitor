<p align="center">
  <img src="docs/screenshots/home.jpg" alt="The homepage: Stop endlessly searching for that deal." width="100%">
</p>

<h1 align="center">Marktplaats Monitor</h1>

<p align="center">
  Say what you want and your max price. It watches <a href="https://www.marktplaats.nl">Marktplaats</a> and messages you on Telegram when a good one shows up.
</p>

> [!WARNING]
> **Not maintained.** I built this for fun and ran out of time. It works, it is not finished, and I no longer host it. Fork it, run it yourself, send a PR.

<table>
  <tr>
    <td width="50%"><img src="docs/screenshots/price-checker.jpg" alt="Price checker"><p align="center">Price checker</p></td>
    <td width="50%"><img src="docs/screenshots/scam-check.jpg" alt="Scam check"><p align="center">Scam check</p></td>
  </tr>
  <tr>
    <td width="50%"><img src="docs/screenshots/bargain-or-not.jpg" alt="Bargain or not"><p align="center">Bargain or not</p></td>
    <td width="50%"><img src="docs/screenshots/ai-agents.jpg" alt="AI agents over MCP"><p align="center">AI agents (MCP)</p></td>
  </tr>
</table>

## Run it

You need Docker with Docker Compose. Nothing else: the build installs and tests everything inside Docker.

```sh
git clone https://github.com/MorrisHannessen/marktplaats-monitor.git
cd marktplaats-monitor
cp .env.example .env    # set the two keys and the seven database passwords
docker compose up -d --build
```

Open [http://localhost:8080/account-maken](http://localhost:8080/account-maken) and sign up, then make that account an admin with `docker compose run --rm migrate make-admin <your email>`. Monitoring and Telegram start switched off: add a product, then start monitoring when you are ready.

The [quick start guide](docs/QUICK-START.md) shows how to generate the keys and passwords, and what to do when the first start fails.

> [!IMPORTANT]
> This is an independent project. The Marktplaats search endpoint it uses is unofficial, and Marktplaats' robots.txt disallows crawling it. Read the [access notes](docs/ACCESS.md) before you turn on monitoring.

## What works

- **Following products.** Each with its own search, max price and alert rules. Several scrapers share one polite queue, each through its own proxy if you want. ([Scrapers](docs/SCRAPERS.md))
- **Price checker.** Type any product and get the usual asking price and three offer ranges, from up to 100 recent listings.
- **Scam check.** Every listing gets a risk score from checks on the listing, the seller and the photos, with an AI model as a second opinion if you add an OpenAI key. ([Scam rules](docs/SCAM.md))
- **Telegram alerts** for new deals and price drops, in each account's own chat. ([Telegram](docs/TELEGRAM.md))
- **Accounts.** Sign-up with an email code, password reset, roles, Dutch and English.
- **AI agents.** Claude, ChatGPT, Claude Code, Codex and others can follow products, read deals and check prices over MCP. ([AI agents](docs/MCP.md))
- **Admin pages** for the scrapers and the deal rules, where you can try a rule on real data before saving it.

<table>
  <tr>
    <td width="50%"><img src="docs/screenshots/deal-rules.jpg" alt="Deal rules"><p align="center">Deal rules</p></td>
    <td width="50%"><img src="docs/screenshots/scrapers.jpg" alt="Scrapers"><p align="center">Scrapers</p></td>
  </tr>
</table>

## What is not finished

- **It finds too few real deals.** A "good deal" needs a market price, and the groups it compares within are so strict that one rarely forms. This is the best place to start. ([How deals are picked](docs/DEALS.md))
- **The AI buyer** that bids, talks to the seller and plans the pickup is half built. It runs against a fake Marktplaats and has never talked to the real one. ([The AI buyer](docs/BUYER.md))
- **The legal pages** still describe my old hosted instance. Change them before other people use yours.

Everything else that was planned is in the [issues](../../issues). The ones marked `good first issue` are small and self-contained.

## How it is built

One Docker Compose stack: a Go web app that serves a React dashboard, scrapers that do the searching, PostgreSQL for accounts and products, MongoDB for the listings.

- [Architecture](docs/ARCHITECTURE.md): the parts, how one check becomes an alert, where the data lives.
- [Building on it](docs/BUILDING-ON-IT.md): "if you want to change X, look at Y", with walk-throughs for a deal rule, an alert channel, an MCP tool, a page, a migration and another marketplace.
- [Development and tests](docs/DEVELOPMENT.md)
- [Contributing](CONTRIBUTING.md)

## More docs

**Using it:** [Quick start](docs/QUICK-START.md) · [User guide](docs/USER-GUIDE.md) · [Watch settings](docs/SETTINGS.md) · [Telegram](docs/TELEGRAM.md) · [AI agents](docs/MCP.md) · [Deals](docs/DEALS.md) · [Scam check](docs/SCAM.md) · [Message drafts](docs/MESSAGING.md) · [Access notes](docs/ACCESS.md)

**Running it:** [Operations](docs/OPERATIONS.md) · [Scrapers and proxies](docs/SCRAPERS.md) · [Monitoring](docs/MONITORING.md)

**Working on it:** [Design](docs/DESIGN.md) · [HTTP API](docs/API.md) · [A signed-in Marktplaats session](docs/BUYER-SESSION.md) · [The AI buyer's threat model](docs/BUYER-THREATS.md) · [Migration rules](internal/db/migrations/README.md)

## License

[MIT](LICENSE)

# Quick start

This runs the whole stack on your own machine with Docker Compose: the web app, the scraper, Postgres and MongoDB.

## Requirements

- Docker with Docker Compose (Docker Desktop on Windows and macOS).
- Nothing else. Docker uses Bun to install, test and build the frontend, and Go to build the two programs. No local Bun, Go or Node.js installation, external fonts or separate frontend server is needed.

## 1. Get the code

```sh
git clone https://github.com/MorrisHannessen/marktplaats-monitor.git
cd marktplaats-monitor
```

## 2. Create `.env`

Copy `.env.example` to `.env`. Git ignores `.env` and Docker leaves it out of the build context; never commit it.

Add seven database passwords. Generate each one separately; hex keeps them safe inside the connection URLs.

In PowerShell:

```powershell
1..7 | ForEach-Object { $b = New-Object byte[] 24; [Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($b); -join ($b | ForEach-Object { $_.ToString('x2') }) }
```

On Linux or macOS:

```sh
for i in 1 2 3 4 5 6 7; do openssl rand -hex 24; done
```

```dotenv
POSTGRES_ADMIN_PASSWORD=...
POSTGRES_MIGRATE_PASSWORD=...
POSTGRES_APP_PASSWORD=...
POSTGRES_SCRAPER_PASSWORD=...
MONGO_ROOT_PASSWORD=...
MONGO_MIGRATE_PASSWORD=...
MONGO_APP_PASSWORD=...
```

The `ADMIN`/`ROOT` passwords are for the database superusers, which only you use for administration. The `MIGRATE` passwords are for the accounts the migrate step changes the schema with, and the `APP` passwords for the accounts the app signs in with. `POSTGRES_SCRAPER_PASSWORD` is for the scrapers' own login, which may only touch what a scraper needs. The others are applied when the database volumes are first created, and changing them in `.env` afterwards does not change the stored passwords; the scrapers' one is set again at every start.

Add the app key too. The app seals credentials such as the Telegram token with it, and refuses to start without it. Keep a copy in your password manager; see [the app key](OPERATIONS.md#the-app-key).

In PowerShell:

```powershell
$b = New-Object byte[] 32; [Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($b); [Convert]::ToBase64String($b)
```

On Linux or macOS:

```sh
openssl rand -base64 32
```

```dotenv
APP_ENCRYPTION_KEY=...
```

Make a second key the same way for the scrapers. It must differ from the app key: it opens only their copy of the OpenAI key, so the scrapers don't get the app key.

```dotenv
SCRAPER_ENCRYPTION_KEY=...
```

`.env.example` lists the optional settings too: a proxy for the scraper, how long searches are kept, the AI model and daily budget of the scam check, and the email provider for password reset links. On your own PC, Mailpit catches those emails instead ([Development](DEVELOPMENT.md#email-on-your-own-pc)).

## 3. Start the stack

```sh
docker compose up -d --build
```

`docker compose up` waits for Postgres and MongoDB to report healthy, runs `migrate`, and starts the app once that succeeded. After a reboot, Docker starts the databases and the app at once instead (migrate already ran); the app then retries until the databases answer. If migrate fails, `docker compose up` stops with its error and `docker compose logs migrate` shows why.

## 4. Open the app

Open [http://localhost:8080/account-maken](http://localhost:8080/account-maken) and sign up with your email. The port is bound to your machine's loopback interface, not the LAN. The container runs as a non-root user with a read-only root filesystem; the data lives in the Postgres and MongoDB volumes.

A new account is a normal user. Make yours an admin, so you can manage the shared connections (Telegram, the AI scam check, the Marktplaats account) and track as many products as you want. This only works on the server, and it says when the account signed up, so you can check it is yours:

```sh
docker compose run --rm migrate make-admin you@example.com
```

You don't need to sign out: the role takes effect at once. See [roles](OPERATIONS.md#roles).

**Monitoring and Telegram start disabled.** Choose your filters in the web UI, save them, then select **Start monitoring** when ready. **Pause monitoring** stops the loop; **Check now** requests one check without enabling it. Both automatic and manual checks respect the persistent cooldown.

> [!IMPORTANT]
> The website endpoint is unofficial. It worked in earlier tests, but Marktplaats' robots.txt disallows crawling it, and no permitted polling rate was established. A successful request does not establish permission for unattended use. Read [the access notes](ACCESS.md) before enabling collection. Collection uses no account authentication or access-block bypass. Optional account OAuth is separate from collection; see [messaging setup](MESSAGING.md).

## Next steps

- [User guide](USER-GUIDE.md): products, deals and the price checker.
- [Telegram alerts](TELEGRAM.md): set up the bot, link your chat and send a test alert.
- [Operations](OPERATIONS.md): update a running stack, follow the logs, run one-shot commands.

## When the first start fails

The first-start scripts in `config/postgres-init/` and `config/mongo-init/` run only while a database volume is still empty. If the first start is interrupted (for example a missing password or a crash), the volume keeps its half-initialised files, the scripts never run again, and the app keeps failing with an authentication error. Before any real data exists, the fix is to stop the stack and remove only the affected volume (`marktplaats-monitor_postgres-data` or `marktplaats-monitor_mongo-data`) with `docker volume rm`, then start again.

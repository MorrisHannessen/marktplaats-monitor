# Operations

Running the stack day to day. Run the commands from the repository root.

On a server that runs a built image with `compose.prod.yaml` ([On a server](#on-a-server)), read every `docker compose` below as `docker compose -f compose.yaml -f compose.prod.yaml`, with `IMAGE` set.

## Updating a running stack

When updating a running stack, run migrate on its own before replacing the app. `docker compose up` removes the old app container before migrate runs, so a failing migration would leave no app running at all:

```sh
docker compose build
docker compose run --rm migrate   # stops here, with the old app still running, if a migration fails
docker compose up -d
```

`up` runs migrate once more; with nothing left to do, that takes well under a second. Do not script `docker compose up migrate` instead: it reports success even when migrate fails.

`docker compose run --rm migrate` starts `db-users` first, which creates the scrapers' database login when it is missing (#137). A deploy script that runs migrate in another way must run `docker compose run --rm db-users` before it. Without that login, migration 00031 stops with "the role monitor_scraper is missing", and nothing changes.

### Before an update

1. **New required settings** go into `.env` first: Compose refuses to start without them. Compare your `.env` with `.env.example` after pulling.
2. **The AI buyer stays off** ([below](#the-ai-buyer-on-a-server)) while a P1 in [the threat model](BUYER-THREATS.md) is open.
3. **The privacy policy's and the terms' dates and facts.** The legal pages read who runs the service, and since when each page applies, from `frontend/src/facts.ts`. They still describe the author's hosted instance, which is shut down: change them before other people use yours. `bun scripts/check-facts.ts` (in `frontend/`) fails while one is a placeholder.
4. Before anyone other than you uses the AI buyer, set `BUYER_AI_DISCLOSURE=first`, so its first message says it is an AI (EU AI Act).

Schema changes keep working for the build before them ([migration rules](../internal/db/migrations/README.md)), so going back to the previous image after a failed update is safe: it starts on the newer schema.

## On a server

`compose.yaml` builds the image where it runs and publishes the app on loopback only, which is right for your own PC. `compose.prod.yaml` on top of it runs an image you built before, adds Caddy for HTTPS and sends the logs to the host's journal:

```sh
docker build -t marktplaats-monitor .        # or pull one you pushed to a registry
export IMAGE=marktplaats-monitor
docker compose -f compose.yaml -f compose.prod.yaml run --rm migrate
docker compose -f compose.yaml -f compose.prod.yaml up -d --no-build --wait
```

The Dockerfile cross-compiles, so `docker build --platform linux/arm64 .` on an amd64 machine gives an image for an arm64 server. This repository has no deploy step and pushes no image: [CI](DEVELOPMENT.md#ci) only builds and tests. See [HTTPS with Caddy](#https-with-caddy) for the domain, [Data and backups](#data-and-backups), and [Monitoring](MONITORING.md).

## Logs

Follow searches live:

```sh
docker compose logs --follow --tail 100 scraper scraper-2 scraper-3
```

Each actual query logs its watch ID, search phrase, sorting, offset and page size. It then logs the result count and request duration, followed by **every returned listing's title, ID and price**, including repeat listings and those rejected by deal filters. A final summary reports new IDs and queued alerts. Empty results, failed requests and cancellations are logged too. A `product found` line means the source returned it, not that it is a good deal or triggered Telegram.

Logs go to the terminal (stderr); no Grafana or extra service is required. Press **Ctrl+C** to stop following logs without stopping monitoring. Paused watches and cooldown checks do not produce search logs. Locally, Compose keeps two files of up to 5 MB each; older logs are rotated away. With `compose.prod.yaml` the containers log to the host's journal instead ([Monitoring](MONITORING.md)). Raw responses, descriptions, request URLs and Telegram credentials are not logged. The CLI `search` command still writes its JSON result to stdout separately.

## Commands

The image builds both programs automatically. Run one-shot commands in temporary containers:

```sh
# One request, JSON output, no listing changes or alerts:
docker compose run --rm --no-deps scraper search -query "ps5" -limit 10

# One check of a watch, saving listings and queuing alerts:
docker compose run --rm --no-deps scraper once -watch <ID>

# Inspect saved state or validate/display config, without a Marktplaats request:
docker compose exec app marktplaats-monitor status
docker compose exec app marktplaats-monitor config -watch <ID>

# The AI buyer (docs/BUYER.md): a dry run on a real deal, which the buyer
# service (profile buyer, BUYER_AGENT=on) decides without sending anything:
docker compose run --rm app buyer-dry-run -watch <ID> <listing ID>

# Logs, stop and restart:
docker compose logs --tail 50 app
docker compose stop
docker compose up -d
```

The scraper's `once` checks a watch even when it is paused, but only when it is due and the scraper's request slot is free, never while another scraper checks it, and never one of a blocked account. The web app sends the alerts it queues. `search` is an explicit diagnostic one-shot and does not use the request slot; do not schedule repeated `search` calls as a workaround.

The web app's flags are `-config`, `-addr` and `-watch`; the scraper's are `-config`, `-watch`, `-query` and `-limit`. `once` needs `-watch ID`, and `config` needs `-watch ID` or `-config FILE`; `status` shows only the scrapers unless it gets one. `once` always uses the watch's saved settings; for `search`, `-config`, `-query` and `-limit` override them. A custom file in the mounted folder can be used with `search -config /app/config/other.json`. Query overrides retain other categories/filters; clear those when switching product categories.

## Roles

Every account is a normal user or an admin. Admins track as many products as they want and manage the shared connections; normal users follow one product at a time, which they can swap for another, and only see their own. The app has no way to change a role: only these commands can, because only the `migrate` service's database login may write that column.

```sh
# Sign up first, at /account-maken. It prints when the account signed up, so check it is yours.
docker compose run --rm migrate make-admin you@example.com

# They keep their products, but can't add or restore one while they're at the limit.
docker compose run --rm migrate remove-admin someone@example.com
```

A change takes effect at once, without signing out; an open tab picks it up when you return to it. `make-admin` refuses a blocked account: unblock it on the Gebruikers page first. It unlinks the account's Telegram chat, because an admin's chat says yes for the AI buyer and must be linked from the dashboard itself ([threat model](BUYER-THREATS.md)); the chat isn't told, so link it again there. `remove-admin` refuses to remove the last admin. It also turns message drafts off on all of that account's products, archived ones too, and cancels the open ones, because they use the shared Marktplaats account. It switches their [Koopregels](SETTINGS.md#koopregels-the-ai-buyers-limits) off the same way. The account's Telegram alerts stay: the chat is its own.

## Email and password reset

The app sends these emails, in the account's language:

- at sign-up (#18): the 6-digit code with its link, or "Je hebt al een account" when the address has one;
- the reset link from "Vergeten?" on the log-in page (#16), and "Je wachtwoord is gewijzigd" after every password change;
- from the account page (#17): the link to confirm a new address, "Je e-mailadres is gewijzigd" with the link to change it back, "Je account is verwijderd" and "Je account is hersteld".

And one to ourselves: a message from the question form on the homepage ("Nog vragen?") goes to `CONTACT_EMAIL`, in Dutch, with the visitor's address, the language of the page they wrote from, and their text. Its Reply-To is the visitor's address, so **Beantwoorden** in our own inbox answers them. The form needs no account; one IP may send 5 an hour, and signed-out visitors together 30 a day, so the provider's quota stays for sign-up codes and reset links (after that the form asks to email us directly, the log says `contact message refused`, and the alert **Contactformulier vol** fires). A signed-in account has 5 a day of its own, apart from those 30, so it can still write when they are used up; all accounts together 100. A hidden field that only bots fill in gets the normal answer, and nothing is sent.

**How it sends.** A request never talks to the email provider. It adds the email to the outbox (the `emails` table in Postgres), and one web copy sends what's due every few seconds, under an advisory lock. So a request takes the same time whether an email goes out or not, and an email is retried while the provider is down: after 30 seconds, 2 minutes, then every 10 minutes. An email with a link is given up when its link stops working: a reset email after an hour, the confirm link after 24 hours, the email with the link to change it back after 7 days, a message from the question form after 3 days. The others are given up after a day. Once an email is sent or given up, its subject and text are emptied, so no reset link stays in the database, and neither does a visitor's address or message. Rows are deleted after 30 days. The logs show the account's ID and the outcome, never the address, the link or a visitor's message.

**Settings**, in `.env`:

```text
APP_URL=https://example.com          # links in emails start with this, never with the request's Host
SMTP_HOST=...                        # empty: emails wait in the outbox and expire there
SMTP_PORT=587
SMTP_USERNAME=...
SMTP_PASSWORD=...
SMTP_FALLBACK_HOST=...               # optional: a second provider for what the first refuses
SMTP_FALLBACK_PORT=587
SMTP_FALLBACK_USERNAME=...
SMTP_FALLBACK_PASSWORD=...
MAIL_FROM=Marktplaats Monitor <noreply@example.com>
MAIL_REPLY_TO=...                    # optional: where replies go
CONTACT_EMAIL=contact@example.com    # where the question form on the homepage sends; empty: the form says email is off
MAIL_ENABLED=                        # false: email off, see "Email off" below
BUYER_SEND_ENABLED=                  # true: the AI buyer's sender and inbox reader run (#75); off by default
BUYER_SEND_GAP=                      # least time between an account's actions (default 15s, at least 5s)
BUYER_SEND_DAY_CAP=                  # an account's most actions a day (default 100, 1 to 1000)
MARKTPLAATS_SESSION_LIVE=            # true: the AI buyer's Marktplaats session may be connected and used (#74); off by default, and then nothing is connected, kept alive or sent
BUYER_SESSION_DAY_REQUESTS=          # an account's most requests on its session a Dutch day, reads and keep-alives included (default 2000, 100 to 20000); not active until a session can be connected (#74)
BUYER_READ_GAP=                      # least time between an account's requests (default 10s, at least 2s)
```

STARTTLS is required: a server that doesn't offer it gets no password and no email. `SMTP_TLS=none` exists only for Mailpit on your own PC ([DEVELOPMENT.md](DEVELOPMENT.md)): it only works with `SMTP_HOST` `mailpit` or `localhost`, and refuses a username or password. `serve` stops at startup when the settings don't add up, or when `APP_URL` isn't a plain address such as `https://example.com` (no path) or `CONTACT_EMAIL` isn't just an address (no name), and warns when `SMTP_HOST`, `APP_URL` or `CONTACT_EMAIL` is empty. `docker compose restart` doesn't read `.env` again: after changing these, run `docker compose up -d`.

**Two providers.** Any provider with SMTP and STARTTLS on port 587 works. `SMTP_*` is the first, and the optional `SMTP_FALLBACK_*` a second one. Both send for your domain, from the same `MAIL_FROM`, each with its own DKIM record in the domain's DNS. Free plans are small (think 100 emails a day, or a few hundred a month), and every sign-up needs its code email (#18), so with both used up nobody can sign up, and resets stop too. Grafana's alert emails (`monitoring/compose.yaml`) go through `SMTP_*` too, never the fallback, so they stop with the first provider's quota, from `MONITORING_MAIL_FROM`: a plain address like `noreply@example.com`, since Grafana refuses `MAIL_FROM`'s `Name <address>` form (see [Monitoring](MONITORING.md)).

**Email budget.** So that nobody can use up those quotas with made-up addresses, the app queues at most `MAIL_BUDGET_HOUR` emails in a clock hour and `MAIL_BUDGET_DAY` in the current clock hour and the 24 before it, 40 and 90 by default (#106). Within minutes around the turn of an hour that can be twice the hour's budget. The defaults fit a plan of 100 emails a day and 3,000 a month; set them below what your own provider allows. Every email counts, in the `mail_budget` table, but not all may use all of it:

| Emails | May use | When it's full |
|---|---|---|
| Sign-up and sign-in codes, "you already have an account", the contact form, the reset form's link | 75% | 429 `mail.budget`, for every address alike |
| An email change, the admin's reset link | 100% | 429 `mail.budget` |
| Deal alerts | 50% | not emailed for now; Telegram as always, and the alerts go in the next email. Without Telegram, an alert that would be over a day old by then is cancelled: older ones are never emailed |
| "Your password, email or account changed" | 110% | not sent, but the change goes ahead; also past 5 of a kind to one account in a day |

So a quarter of the budget stays for the signed-in accounts' own links, which made-up addresses can't reach, and alerts can't crowd out a sign-up. The routes ask after their own checks (the body, the IP limit) and before they look anything up, and a request that emails nobody (an unknown address for a reset, an admin's code, a second "you already have an account", a resend for an account that went) takes a slot as if it did, so neither the answer nor the counter tells an address with an account from one without. A refusal counts in `mm_mail_budget_refused_day`, a held-back alert email in `mm_mail_alerts_held_day`, and the alert "E-mailbudget op" goes out before the codes' share runs out ([MONITORING.md](MONITORING.md)). Raise the numbers in `.env` together with the provider's plan, and run `docker compose up -d`. Both 0 switches the budget off; the app warns about that at startup. Otherwise each is from 2, so every group gets an email, to 100,000.

When the first provider refuses an email, or can't be reached, the outbox hands the same email (same Message-ID) to the fallback at once. The log then shows `email not sent by the first provider; trying the fallback` with the first one's error, and `email sent` with `provider=fallback`. When both refuse, the email waits and is tried again, as above, and `last_error` in the outbox keeps both reasons. An address the provider can't take (`ErrBadAddress`) never goes to the fallback. At startup `serve` logs `email providers` with both hosts. `SMTP_FALLBACK_TLS` works like `SMTP_TLS`. `SMTP_FALLBACK_HOST` without `SMTP_HOST` stops `serve` at startup. An email the provider took counts as sent even when the connection breaks after that, so it never goes out twice.

An example, with a provider whose SMTP user is fixed and whose password is an API key:

```text
SMTP_HOST=smtp.provider.example
SMTP_PORT=587
SMTP_USERNAME=...
SMTP_PASSWORD=...                    # where the provider offers it, a key that may only send
SMTP_FALLBACK_HOST=...               # optional: the second provider's SMTP settings
SMTP_FALLBACK_PORT=587
SMTP_FALLBACK_USERNAME=...
SMTP_FALLBACK_PASSWORD=...
```

Keep both passwords in your password manager. To add or change one: put the lines in `.env`, run `docker compose up -d`, and check the log for `email providers` and then `email sent` after a test with your own account.

The app writes its own emails (`internal/mail`) and sends them ready-made: no provider's templates are used. `go run ./cmd/mail-templates` writes copies of them as provider templates, to look at; they don't change what is sent.

**Email off.** While no provider can send yet (such as one still reviewing the domain), `MAIL_ENABLED=false` in `.env` switches email off, so people can sign up anyway. Then:

- **Sign-up** makes the account at once and signs it in, without a code: the address isn't confirmed. The form's checks and its limit stay (5 an hour per IP), and a sign-up that was still waiting for its code is replaced. An address that has an account, blocked and deleted ones included, gets "Er is al een account met dit e-mailadres", so sign-up does tell who has an account while email is off.
- **What needs an email** says email is off (`503 mail.off`): the reset form, the code and link of a sign-up, a new address on the account page, **Send a reset link** on the Gebruikers page, and the question form on the homepage. An account without a password whose sign-in is more than 10 minutes old can't make an AI key, let an app in, link Telegram (#158) or set its first password (#107): that needs a code from the mail. It signs in again once email is back, or an admin sends it a link with `reset-password`. Reset links that were already sent keep working, a waiting address can still be cancelled, and `reset-password` on the server still prints a link: it's the way in for someone who forgot their password now. They ask through Contact; send the link to the account's own address, from your own mailbox.
- **Everything else still happens, without its email**: a password change or reset, a delete by the owner or an admin, a restore, an address change from a link sent earlier (the old address then gets no link to change it back). Nothing is queued and nothing is sent. Emails queued before the switch wait in the outbox: they go out if email is back on before they're given up (**How it sends**, above), and expire unsent otherwise.
- `SMTP_*`, `MAIL_FROM`, `MAIL_REPLY_TO` and `CONTACT_EMAIL` are ignored, so they may stay. A `CONTACT_EMAIL` that isn't just an address still stops `serve` at startup. Another value than `true`, `false` or empty stops `serve` at startup, and `reset-password` too. `serve` logs a warning that starts with `MAIL_ENABLED=false: email is off` at startup.

To switch it off, put this line in `.env` and run `docker compose up -d` (`restart` doesn't read `.env`):

```text
MAIL_ENABLED=false
```

To switch email back on once the provider can send, remove the line or make it `true`, and run `docker compose up -d` again. The SMTP settings from the steps above count again then: `serve` stops at startup when they don't add up. Check the log for `email sent` after a test with your own account.

Switching back on doesn't confirm the accounts made meanwhile. Nothing marks them; on the Gebruikers page they are the ones that signed up while email was off. Their emails go to the address that was typed, so whoever reads that inbox can also take the account over with a reset link.

**The form** (`POST /api/password-reset`) answers the same, in the same time, for an unknown address, an admin, a blocked account and a normal account. Only a normal account that isn't blocked gets an email, at most 3 an hour (the Gebruikers page's links count too); one client IP may ask 10 times an hour. A link works for an hour, once, and only the newest one of an account. Choosing the new password signs the account out everywhere. Wrong links count as failed sign-ins, so they lock the IP out like wrong passwords.

**An admin, or someone without access to their mailbox,** gets a link on the server. The form never sends one to an admin:

```sh
docker compose run --rm migrate reset-password you@example.com
```

It prints a link that works for an hour, once, and emails nothing. Open it in the browser and choose the password there, so it never shows up in a terminal. Choosing it still sends the account the "changed" email, so the owner hears about it; while email is off nobody is emailed, and the command says so. `make-admin` ends all of the account's links.

It also works for a deleted account (#17), so you can help someone back in; signing in then offers to restore the account while its 30 days last. After them, add `-restore` (see Deleted accounts). For a blocked account it sets the password, but signing in waits for the unblock; `-restore` refuses a blocked account.

It needs `APP_URL` for the link. Before the domain answers, reach the app through an SSH tunnel (`ssh -L 8080:127.0.0.1:8080 <your-server>`) and give it that address for this one run: `docker compose run --rm -e APP_URL=http://localhost:8080 migrate reset-password you@example.com`.

## Deleted accounts

Deleting an account on the account page (#17) is soft: the account can't sign in, its products are archived and stop, and everything else stays, so signing in again within 30 days offers **Account herstellen** (#113: someone who had the password, and was why the owner deleted it, can't bring it back later; within the 30 days the deletion email's "not you? choose a new password" is the owner's defence). The products come back paused, as far as the limits allow. Nothing wipes a deleted account yet: that rule comes with #14's privacy work, and until then the privacy policy says so.

- **Restoring after the 30 days.** Signing in says it can't be restored and points to Contact. Anyone can type any address in the contact form, so first ask by email to the account's own address, and go on only when that mailbox answers. Then:

  ```sh
  docker compose run --rm migrate reset-password -restore someone@example.com
  ```

  It opens the 30 days again from now, with the account's products, makes the old password stop working at once (so only the link lets anyone in), and prints a reset link. Send that link to the account's address, from your own mailbox; signing in with the new password offers **Account herstellen**. If the link runs out unused, run the command again. It refuses a blocked account: unblock it first, if it should come back.
- **An admin** can't delete their account on the page. Run `remove-admin` first (it refuses the last admin), then delete it there.
- **An admin can delete someone else's account** on the Gebruikers page (below), with the same effects, the email included. Signing in still offers the restore for 30 days, unless the account is blocked too.
- **`make-admin`** refuses a deleted account; `reset-password` works for one.
- **The owner asks to erase it** (the policy promises within a month). Every table that points at `users` deletes along with it, and the search log in MongoDB goes after its 30 days anyway:

  ```sh
  docker compose exec postgres psql -U monitor_migrate -d monitor -c "DELETE FROM users WHERE email = 'someone@example.com' AND deleted_at IS NOT NULL"
  ```

  It says `DELETE 1`. Backups keep it for as long as you keep them.
- **Someone changed the address and deleted the account.** The link to change it back, sent to the old address, still works for 7 days: it puts the address back, makes the password stop working and leads to a new one. Signing in then offers the restore.
- **A rollback** to the release before #113 restores a deleted account at any age while it runs.
- **A rollback** to a build from before #17 doesn't know `deleted_at`: while it runs, deleted accounts can sign in again. The migration's Down drops the column, so only roll the database back if you mean to bring every deleted account back.

## The Gebruikers page (Users)

Admins have a page with every account, newest first: its role, when it signed up and last signed in (with its password, or by confirming its sign-up; empty for an account that hasn't since this page came), how many products it follows and how many of those are switched on, its working sessions, a new address waiting for its link, and whether it is blocked or deleted. It also lists the sign-ups still waiting for their code (#18).

For another account, an admin can:

- **Sign out everywhere**: every session of the account ends, and so do its AI keys, the apps it let in, its Telegram link (the chat is told) and a waiting address change (#107). This also works for another admin.
- **Send a reset link**: the same email as "Vergeten?" on the log-in page, in the account's language. It counts toward the form's 3 an hour, so a fourth is refused. Not for an admin, a blocked or a deleted account: `reset-password` on the server does those. Without `APP_URL`, or while email is off, it sends nothing and the page says why.
- **Block** and **unblock**. A blocked account can't sign in: the right password gets "Dit account is geblokkeerd. Denk je dat dit niet klopt? Neem contact met ons op.", a wrong one the usual answer, so the message never tells someone without the password. Blocking ends its sessions, reset links, waiting address change, AI keys, apps, Telegram link and codes (the chat isn't told, and the unblock doesn't link it again), fails its open price checks and cancels the alerts that were waiting. Its products keep their settings, switched on or off, but aren't checked and send no alerts until it is unblocked; a check that was running as it was blocked throws its results away. After the unblock the products go on as they were, Telegram alerts once the chat is linked again, and the account can sign in again; a deleted one can be unblocked too, after which signing in offers the restore. Neither sends an email. An admin can't be blocked.
- **Delete**: the same as the owner deleting it on the account page (above), without their session. It asks for the admin's own password, which counts like a sign-in attempt: five wrong ones lock the IP out for a minute.

**Password hashes.** Each one is 600,000 rounds of PBKDF2. The app hashes at most half its cores' worth at once, at least one; a request waits for a slot at most 5 seconds, with at most 32 waiting, and otherwise gets 503 with `Retry-After` and "Het is nu erg druk. Probeer het zo opnieuw." That holds for sign-in, sign-up, reset, the first password and every password check. The limits are `HashSlots`, `HashWait` and `HashQueue` in `internal/store/hash_limit.go`. `/metrics` shows the waits and the 503s ([Monitoring](MONITORING.md)).

None of these works on your own account, which has the account page, and none changes a role: that stays with `make-admin` and `remove-admin`. The log has a line `admin action` for each, with the admin's ID, the account's ID and the action, never an address.

A rollback to a build from before this page doesn't know `blocked_at`: while it runs, blocked accounts can sign in again and their products are checked. The migration's Down (00012) drops `blocked_at` and `last_sign_in_at`, so only roll the database back if you mean to unblock every account.

## Sellers' data

Listings and seller profiles are personal data of the sellers on Marktplaats. Why the author's hosted instance kept them, and for how long, is in [the legitimate-interest assessment](LEGITIMATE-INTEREST.md); the app's privacy policy (`/privacy#verkopers`) promises the same. Both commands delete from MongoDB, which only the `migrate` login may, so they run through the `migrate` service, like `make-admin`:

```sh
# Every night: listings and sellers no search returned for 90 days, and what
# Postgres keeps about those listings; saved deals a product hasn't found for
# a year; price checks older than a day; the AI buyer's negotiations: stops
# the ones idle for 30 days (180 after money moved), blanks the texts of those
# that ended 90 days ago and deletes those that ended a year ago (docs/BUYER.md).
docker compose run --rm migrate prune-listings

# A seller objects: give their seller ID, the link to their profile
# (marktplaats.nl/u/<name>/<id>) or a link to one of their listings. Without
# -yes it only says who that is and what it would delete.
docker compose run --rm migrate forget-seller https://www.marktplaats.nl/u/naam/12345678/
docker compose run --rm migrate forget-seller -yes https://www.marktplaats.nl/u/naam/12345678/
```

`prune-listings` is safe to repeat and to stop halfway. Nothing in this repository schedules it: on a server, run it every night yourself, with cron or a systemd timer. Without that, the privacy policy isn't true.

The scraper saves a deal on its own when a listing scores as a good deal, and nobody unsaves it, so "saved" doesn't mean a user chose to keep it. That's why saved deals have a limit too (`SavedDealRetention`).

### When a seller objects

1. **Check who is asking.** Anyone can send us someone else's profile link, and forgetting is permanent. Ask the seller to prove the account is theirs. For example, ask them to send us a message from that account through Marktplaats, or to put a code we give them in the description of one of their listings for a day. Mail from an address that Marktplaats shows on their profile also works. Without that, don't run it with `-yes`; reply that we need it.
2. **Dry run.** Run `forget-seller` without `-yes`. It prints the seller ID it found, the name we stored for it, and what it would delete. Check that the name matches the profile they sent. A bare seller ID is taken as it is: when we have no name for it, the dry run says so, and you check the ID against their profile link yourself.
3. **Forget.** Run it again with `-yes`. It first adds the seller ID to `skipped_sellers`. From then on, every scraper drops that seller's listings from its searches before logging or storing anything, price checks leave them out, and a scam check that was already running doesn't write their photo fingerprints, photo check or AI check back. Then it deletes everything Postgres has about them, saved deals included: their watch rows, deals, alerts, AI and photo checks, photo fingerprints, message drafts, the AI buyer's negotiations with them or on their listings, and the price checks that showed one of their listings. Last, it takes their listings out of the stored searches and deletes the listings and their profile from MongoDB. Only the seller ID stays, so they stay skipped.
4. **Reply** to the seller within a month. Keep only the date and the seller ID of the request: you need them after restoring a backup (below).

It's safe to run again. A listing link only works while we still have that listing; otherwise ask for the profile link. A search that was halfway through saving when the seller was added to the skip list can still store their listing, a fraction of a second later. Run the dry run again after a few minutes: it should find nothing to delete, and if it does, run it with `-yes` once more.

## When a scraper stops

HTTP access errors, redirects or changed response shapes stop the scraper that got them, with a stop reason, while the UI remains available. It keeps its place: no other scraper takes over its products ([How many scrapers work](SCRAPERS.md#how-many-scrapers-work)). The admin's Scrapers page shows which one stopped and why, with **Hervat**. After resolving the cause or obtaining appropriate access, **Clear stop reason** in the product settings, or `docker compose exec app marktplaats-monitor resume`, clears the stop reason of every scraper; it does not send a request, clear a cooldown, or bypass a restriction.

More about scrapers, and running several of them through proxies: [Scrapers and proxies](SCRAPERS.md).

## HTTPS with Caddy

On a server, Caddy answers on ports 80 and 443 and passes requests to the app (`caddy/Caddyfile`, the `caddy` service in `compose.prod.yaml`). It runs only with `COMPOSE_PROFILES=public` in `.env`, so the image workflow in CI, which starts the same file, never asks Let's Encrypt for a certificate. The server's `.env` needs:

```text
COMPOSE_PROFILES=public
APP_DOMAIN=example.com
APP_URL=https://example.com
```

- **`APP_DOMAIN`** is the site Caddy serves; `www.` redirects to it. In production it is also the app's `APP_HOSTS`, and the app trusts Caddy's fixed addresses (`172.31.240.10` and `fd31:240::10`) as its `APP_TRUSTED_PROXIES` (below). Setting either one in `.env` overrides that.
- **The certificate** comes from Let's Encrypt only (`acme_ca`), so a CAA record on the domain can name Let's Encrypt alone. Keep the `caddy-data` volume: Let's Encrypt issues at most 5 certificates a week for the same names. Watch the first one arrive with `docker compose logs -f caddy`.
- **HSTS** is one year (`max-age=31536000; includeSubDomains`, #171). No preload. On a new domain, consider starting with a short `max-age` in `caddy/Caddyfile` until HTTPS works.
- **A changed `caddy/Caddyfile`** needs a reload, since a running Caddy doesn't notice: `docker compose exec caddy caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile`.
- **While the app restarts,** Caddy holds requests for up to 15 seconds instead of answering 502.

### Allowlist before the launch

Until the launch, Caddy can refuse everyone except a few addresses. Put them in the server's `.env`, separated by spaces: single addresses or CIDR ranges, IPv4 and IPv6.

```text
APP_ALLOW_IPS=203.0.113.7 2001:db8:1:2::/64
```

Then run `docker compose up -d --wait`. The list is part of the Caddy container's environment, so this replaces that container, and the site doesn't answer for a few seconds. The app and the databases keep running. A reload of Caddy is not enough.

Everyone else gets a 403 that shows their own address. `/healthz` stays open, for a check after a deploy and for an uptime monitor, and so do the redirects from `www.` and from port 80. Let's Encrypt doesn't need to be on the list: Caddy answers its checks before the list applies.

- **Your address** is on the 403 page: open the site and copy it. The access log has it too (below): a refused request has status 403.
- **IPv6:** allow your whole `/64`, not one address, because your devices keep choosing new addresses within it. Put `/64` after the address the 403 page shows, such as `2001:db8:1:2:a1b2:c3d4:e5f6:1234/64`. A connection with both IPv4 and IPv6 needs both on the list: a browser uses either one.
- **Another network is another address.** A phone on mobile data doesn't use your home connection, and a home IPv4 address can change, for example when the router restarts. When you get the 403 yourself, add the address it shows.
- **A value Caddy can't read,** such as a typo or commas between the addresses, stops Caddy: `docker compose up -d --wait` fails within seconds with `container ... is unhealthy`, and the site is down until you correct the line and run it again. `docker compose logs --tail 5 caddy` names the value it refused. So run the command right after you change `.env`: otherwise the mistake waits for the next deploy, which fails on it and takes the site down.
- **To open the site to everyone,** remove the line and run `docker compose up -d --wait` again.

### Access logs

Caddy writes one JSON line per request to `access.log` in the `caddy-logs` volume, starts a new file every day, and deletes them 13 days after that, so no line is older than 14 days. They keep full IP addresses, for security (the privacy policy says so). Caddy writes `REDACTED` for cookies and `Authorization`, and `caddy/Caddyfile` leaves out the CSRF token and `code` and `state` in query strings, there and in Caddy's own log of failed requests (Docker's log), and Telegram's webhook secret for when alerts use a webhook (#30). The latest requests:

```sh
docker compose exec caddy tail -n 50 /var/log/caddy/access.log |
  jq -c '{ts, ip: .request.remote_ip, m: .request.method, uri: .request.uri, s: .status}'
```

## Behind a reverse proxy

The web app answers only to `localhost`, `127.0.0.1` and `::1`, unless `APP_HOSTS` lists other host names (comma separated, without a port). Behind a reverse proxy such as Caddy, set `APP_TRUSTED_PROXIES` to its IP addresses or CIDR ranges: only requests from those take the client's address from `X-Forwarded-For` (for the sign-in limits) and HTTPS from `X-Forwarded-Proto` (for secure cookies). Requests from anywhere else are judged by their own address, so a client cannot fake its IP. Trust Caddy's own address rather than the whole Docker network: requests through the app's published loopback port arrive from the network's gateway. IPv6 clients are counted per /64, as one subscriber usually has a whole /64. Without `APP_TRUSTED_PROXIES` behind a proxy, every client counts as the proxy, and the app warns about that at startup.

## Data and backups

Postgres is in the `marktplaats-monitor_postgres-data` volume and MongoDB in `marktplaats-monitor_mongo-data`. `docker compose down` preserves them; **`docker compose down -v` deletes both: every watch, listing, alert, account and connection**. The container can restart with Docker, but on a PC the machine must remain awake and Docker Desktop must be running to collect products.

Backups hold the credentials sealed with the [app key](#the-app-key), so never store a copy of `.env` next to them without encrypting it. They still hold accounts and listings, so treat them as secrets.

Backups also still hold the sellers' data that `prune-listings` and `forget-seller` deleted after the backup was made. Keep them only as long as you need them. After restoring one, run `forget-seller -yes` again for every objection since that backup, from the dates and seller IDs you kept, and run `prune-listings`.

## The AI buyer on a server

The AI buyer acts as the user on Marktplaats. Keep these off on a server other people use until every P1 in [the threat model](BUYER-THREATS.md) is closed:
- `BUYER_SEND_ENABLED`: without it, nothing is sent to Marktplaats;
- `BUYER_AGENT`: without it, the agent doesn't run;
- connecting a Marktplaats session (#74).

Check the threat model before every update that changes the AI buyer.

**Switches and caps (#83).** After the release with migration 00037, the buyer is off for every account: switch it on per account on the Gebruikers page. To stop it for everyone at once: the Gebruikers page, or `POST /api/admin/buyer/stop` from a signed-in admin. The caps, in `.env`, then `docker compose up -d`:

| Setting | Default | Range |
|---|---|---|
| `BUYER_OPEN_CAP` | 10 | 1–100 |
| `BUYER_MESSAGE_DAY_CAP` | 40 | 1–1000 |
| `BUYER_BID_DAY_CAP` | 20 | 1–1000 |
| `BUYER_HELD_FOR` | `6h` | `10m`–`48h` |
| `BUYER_AI_DISCLOSURE` | `off` | `first` or `off` |
| `AI_BUYER_ACCOUNT_DAILY_USD` | 0.50 | at least one step |

A value out of range stops start-up. **Rolling back** past 00037: set `BUYER_SEND_ENABLED=false` and `BUYER_AGENT=off` first. The release before has no switch, so it would let the buyer act for every admin again.

## The app key

`APP_ENCRYPTION_KEY` seals the credentials the app keeps in Postgres: the Telegram bot token, the OpenAI API key and the Marktplaats tokens. A copy of the database then shows no credentials. Someone who controls the server can still read `.env`, and the key with it.

Make it with `openssl rand -base64 32`, and keep a copy in your password manager. It belongs in `.env`, never in the database, the repository or the database backups. Compose refuses to start the stack without it, and so does the web app.

**The scrapers' key.** `SCRAPER_ENCRYPTION_KEY` seals only the scrapers' copy of the OpenAI key, which the web app writes when the key is saved and again at every start when the copy doesn't open to the same key (#137). A scraper parses pages sellers control, so it gets only this key, no app key, and signs in with its own database login (`monitor_scraper`), which can't read the session, the other credentials, the buyer's AI spending or the accounts (only whether one is blocked or deleted). A scraper that is handed the app key anyway ignores it and logs a warning. To change the scrapers' key, put a new one in `.env` and run `docker compose up -d`. The scrapers skip the AI check, without pausing it, until the app has written the copy again. One case can still pause it until midnight: after a rollback to a release from before #137 in which an admin saved a new key, the copy holds the old key until the app's next start, and a scraper that checks a listing in those seconds gets OpenAI's refusal. Pasting the key again ends that pause (docs/SCAM.md). Neither `reseal` nor `APP_ENCRYPTION_KEY_PREVIOUS` is involved.

**Changing the key:**

1. Generate a new key. In `.env`, put the new one in `APP_ENCRYPTION_KEY` and the old one in `APP_ENCRYPTION_KEY_PREVIOUS`, then run `docker compose up -d`. `docker compose restart` doesn't read `.env` again. Every web copy and scraper has to run with the new key before the next step, or one still on the old key can seal a value with it again.
2. Seal everything again with the new key:
   ```text
   $ docker compose run --rm app reseal
   Current key 3f9a1c2e. Sealed again with it:
     telegram_credentials.bot_token   was 77d0b412
     chatgpt_auth.tokens              none stored
     ai_credentials.api_key           already current
     marktplaats_account.secret       none stored
   Nothing stored uses 77d0b412 any more. Remove APP_ENCRYPTION_KEY_PREVIOUS and run docker compose up -d.
   ```
3. Wait an hour after step 1, then remove `APP_ENCRYPTION_KEY_PREVIOUS`, and run `docker compose up -d` again. The six-digit codes (sign-up, code sign-in, proof it's you) are kept as a MAC with the app key (#113), which `reseal` can't see: a code sent before step 1 is checked with the previous key until it runs out, after an hour. While step 1 rolls out, a copy still on the old key refuses codes made with the new one; a new code works.

`reseal` lists what it can't open and leaves it alone, and never deletes anything. It also reseals the ChatGPT sign-in from before #32, which this release no longer uses, so a rollback after a key change can still open it. The other way round doesn't hold: the release before #32 doesn't know the OpenAI key. So while rolled back to it, keep `APP_ENCRYPTION_KEY_PREVIOUS` until you're on #32's release again and have run its `reseal`, or paste the OpenAI key again afterwards.

Backups made before the change are still sealed with the old key. Keep that key in your password manager for as long as you keep those backups. Without it, after restoring one you paste the token and the key again.

**Losing the key costs little.** Generate a new one, then paste the bot token under **Profiel → Koppelingen → Telegram-bot**, paste the OpenAI key under **Profiel → Koppelingen → AI-scamcheck**, and connect Marktplaats again. Until you do, the app starts as usual and logs which values it can't open, alerts wait in the queue (one older than the product's maximum alert age is cancelled), and AI checks fall back to the rules.

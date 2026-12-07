# Monitoring

How a server tells its admin that something is wrong (#28). Everything runs on
the server itself, next to the app, except one outside check for when the
server itself is gone. It is optional: the app runs without it. It expects a
Linux host with systemd's journal, the app started with `compose.prod.yaml`,
and a Cloudflare account for the way into Grafana.

```text
 your server ───────────────────────────────────────────────────────────┐
 │  app :9101/metrics ◄─ Prometheus ◄─ Alloy ─ host: CPU, memory, disk   │
 │                                       │                               │
 │  containers' logs, journal ───────► Alloy ──► Loki                    │
 │                                                                       │
 │  Grafana: dashboard + alert rules ──► Telegram "MM beheer", email     │
 │     ▲                                                                 │
 │  cloudflared (connects out) ◄── Cloudflare Access ◄── you             │
 └───────────────────────────────────────────────────────────────────────┘
 An uptime check (outside): GET https://<your domain>/healthz every 5 min
```

## The parts

- **`/metrics` in the app** (`internal/metrics`): its own listener on port 9101 (`METRICS_ADDR`), not published and never served by Caddy. In production it listens only on the app's address on `mm-metrics` (`app-metrics:9101`, an alias on that network alone), not on the app's other networks (#115); if it can't listen there, the app logs `listen for metrics`, keeps running without `/metrics` and tries again every 10 seconds, and "Geen gegevens van de app" fires. It also listens again when serving fails, or when `app-metrics` comes to mean another address of the app (checked every 10 seconds). A `METRICS_ADDR` that isn't `host:port` stops the start. Prometheus reaches it over the `mm-metrics` network (`compose.prod.yaml`), which has nothing else on it and no way out. Every value comes from Postgres when Prometheus asks, every 30 seconds, except the password-hash limiter of the app itself: `mm_password_hash_waits_total` (requests that waited for a slot), `mm_password_hash_busy_total` (requests answered 503 because none came free within 5 seconds, or 32 already waited) and `mm_password_hash_waiting`. Both counters rising fast is a flood of sign-ins or sign-ups (#92). The AI buyer (#75): `mm_buyer_sessions{status}` and `mm_buyer_actions_day{kind,status}` from Postgres, and, since the process started, `mm_buyer_actions_total{kind,result}`, `mm_buyer_inbox_reads_total{result}` and `mm_buyer_bid_changes_total{change}`. Its switches and caps (#83): `mm_buyer_accounts_enabled`, `mm_buyer_stopped{scope="account"|"product"|"all"}`, `mm_buyer_notices_late` (Telegram notices unsent for 15 minutes) and `mm_buyer_caps_hit_day{cap="open"|"messages"|"bids"|"spend"}` (accounts that hit the cap in the last 24 hours). Alerts: "AI-koper staat uit voor iedereen", "AI-koper liep tegen een limiet" and "Koper-AI dagbudget bijna op" (above 80%) once a day; "Koper-meldingen blijven liggen" after 15 minutes; "Marktplaats-sessie van de koper staat stil" (blocked or a challenge, 5 minutes); "Acties van de koper mislukken" (more than 3 failed or unsure in an hour). In `mm_buyer_actions_total`, an action the sender held back right before the write (a stop, a cap) is `result="held"`, not `failed`. OAuth client documents (#104, #121): `mm_oauth_client_fetches_refused_total{reason="failed"|"account"|"total"}` counts the apps that had to wait since the start, by every limit that refused them (an app served from its stored document isn't counted); alert "OAuth-koppelingen moeten wachten" when the hourly total of 100 refused one. The total stays at 100 until that alert shows real apps waiting. `mm_oauth_clients_unused` is the number of registered clients from the last 24 hours that were never used: at 1,000 registration answers 429 for everyone (#110), and the app logs `oauth register refused: too many unused clients`.
- **The monitoring stack** (`monitoring/compose.yaml`): a Compose project of its own, `mm-monitoring`, so a monitoring problem never fails an app deploy. Start it after the app ([Commands](#commands)), and start it again after a change under `monitoring/`.
  - **Prometheus:** metrics, kept 30 days and never more than 2 GB.
  - **Loki:** logs, kept 14 days.
  - **Alloy:** the host's metrics and the host's journal: sshd, the system's services and the containers' logs. In production every container logs to the journal (logging driver `journald`, `compose.prod.yaml` and `monitoring/compose.yaml`), labelled by `container`, `service` and `project` (#170). Alloy has no Docker API: one that lists containers also shows their environment, so every password. Give the journal limits of its own in `journald.conf`, for example `SystemMaxUse=2G` and `MaxRetentionSec=14day`; the containers share it with the rest of the system. All containers' lines count as `docker.service` against journald's rate limit (10,000 lines in 30 seconds). After a deploy, `journalctl -u systemd-journald | grep -i suppressed` should print nothing, and `journalctl --disk-usage` should stay well below 2 GB. `docker compose logs` still works.
  - **Grafana:** the dashboard "Marktplaats Monitor" and the alert rules, all from `monitoring/grafana/provisioning`. Changes made in the UI to provisioned things are refused; change the files.
  - **cloudflared:** the tunnel to Cloudflare. It connects out, so Grafana has no open port.
- **Networks:** Prometheus, Loki, Alloy and Grafana share `collect`, which has no way out of the server. The logs it collects may hold an IP address or an account ID, so nothing it collects may be able to leave. Grafana and cloudflared share `egress`, so the tunnel reaches Grafana and nothing else, not even after someone adds a hostname to it in Cloudflare.
- **Alloy** runs as the image's `alloy` user with the host's `systemd-journal` group (`JOURNAL_GID`, 999 on Debian), not as root: it sees the host's `/` for the disk's size, but can't read anything there that isn't readable for everyone.

## Signing in

`https://grafana.<APP_DOMAIN>` sits behind **Cloudflare Access**: a tunnel and an Access application you make in your own Cloudflare account (Zero Trust). Only the email addresses on the application's policy get in, with a one-time code by email. Grafana then checks Cloudflare's signature on every request (the `Cf-Access-Jwt-Assertion` header, against the team's keys and the application's audience tag) and signs you in by your email, as an admin. Grafana's own sign-up and basic auth are off.

**Without Cloudflare** (Cloudflare down, or the tunnel broken), use an SSH tunnel and Grafana's admin password from `.env` (`GRAFANA_ADMIN_PASSWORD`):

```sh
ssh -L 3000:127.0.0.1:3000 <your-server>
# then open http://localhost:3000 and sign in as admin
```

To let someone else in, add their address to the Access policy in Cloudflare (Zero Trust → Access → Applications → Grafana).

## The alerts

All go to the contact point "MM beheer" (`contact-points.yaml`): a private Telegram group of your own (`ALERTS_TELEGRAM_CHAT_ID`), through a bot of its own (not the app's bot, so alerts still come when the app or its bot is the problem), and email. One message when a problem starts, one when it's solved, and a reminder every 6 hours while it lasts.

| Rule | Fires when | For |
|---|---|---|
| Geen gegevens van de app | Prometheus can't read `/metrics` (the app is down, can't read Postgres, or couldn't listen on `app-metrics`: log `listen for metrics`) | 5 min |
| Er zoekt geen scraper meer | watches are on, but no scraper works | 5 min |
| Een scraper krijgt steeds fouten | a scraper waits after failed searches | 30 min |
| Meldingen blijven liggen | the oldest alert that can be sent has waited more than 15 minutes | 10 min |
| E-mail gaat niet weg | the oldest unsent email has waited more than 10 minutes | 5 min |
| E-mailbudget op | the email budget refused someone in the last 24 hours, or 90% of the open routes' share (three quarters, rounded down) of the hour's or the day's budget is used, so before sign-ups stop ([OPERATIONS.md](OPERATIONS.md), Email budget). Held-back alert emails (`mm_mail_alerts_held_day`) don't count | at once |
| Codes geraden | everyone's wrong sign-in and sign-up codes in the last hour passed half the brake (`mm_code_wrong_hour`, brake `mm_code_wrong_hour_max`); at the brake only networks that signed in during the last 30 days may still try codes | at once |
| Contactformulier vol | the contact form's 30 messages a day from signed-out visitors are used up (`mm_contact_day`) | at once |
| Een opgeslagen sleutel is onleesbaar | a stored token no longer opens with the app key | at once |
| AI-scamchecks staan stil | the AI checks keep pausing after failures (`mm_ai_paused{reason="error"}`, over 20 minutes so the gap between two 15-minute pauses counts) | 1 hour |
| AI-dagbudget op | the AI's daily budget is used up; the message says the budget and the checks of the day | at once, once a day |
| Koper-AI dagbudget op | the AI buyer's own daily budget is used up (`mm_ai_buyer_paused{reason="budget"}`); its negotiations wait until midnight, the scam check goes on | at once, once a day |
| OpenAI-limiet bereikt | OpenAI's spend limit or credit is used up | at once, once a day |
| AI-sleutel werkt niet | OpenAI refuses the API key | at once, once a day |
| De zoekgeschiedenis is onleesbaar | the app can't read MongoDB | 10 min |
| De schijf is bijna vol | `/` more than 80% full | 10 min |
| Het geheugen is bijna op | less than 10% memory available, or more than 1 GB of swap used | 15 min |

The three AI rules that say "once a day" carry the label `notice: daily`. Their own route (`policies.yaml`) sends them to "MM beheer (melding)", the same group and address, with a reminder only after 24 hours and no "solved" message: a budget pause ends by itself at midnight.

When the app or Prometheus is down, only "Geen gegevens van de app" fires: the other rules have no data or fail then, and stay quiet. The rules are made from one list; keep `rules.yaml` in its shape.

**Not here:** the server being down altogether, which nothing on the server can report. Let an uptime service check `/healthz` from outside every few minutes. An expiring certificate shows up there too, as a failing check; Caddy renews a month early. There are no rules for backups or for a failed deploy: this repository has neither.

## Settings

In the server's `.env`, next to the app's (see `.env.example`): `GRAFANA_ADMIN_PASSWORD`, `CF_ACCESS_TEAM`, `CF_ACCESS_AUD`, `CLOUDFLARE_TUNNEL_TOKEN`, `ALERTS_TELEGRAM_BOT_TOKEN`, `ALERTS_TELEGRAM_CHAT_ID`, `ALERTS_EMAIL` and `MONITORING_MAIL_FROM`. Grafana sends its email through the app's SMTP settings (`SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_PASSWORD`), from `MONITORING_MAIL_FROM`: a plain address such as `noreply@example.com`, without a name or `<>`. Grafana refuses the app's `MAIL_FROM` form `Name <address>` ("invalid email address for SMTP from_address config") and restarts in a loop, so it doesn't use `MAIL_FROM`.

## Commands

From the repository root, with the app's `.env`:

```sh
alias mm-monitoring='docker compose -p mm-monitoring --project-directory monitoring -f monitoring/compose.yaml --env-file .env'
mm-monitoring up -d            # also after changing .env
mm-monitoring ps
mm-monitoring logs --tail 100 grafana
```

The `mm-metrics` network belongs to the app's project, so start the app with `compose.prod.yaml` first. `docker compose down` on the app can't remove the network while Prometheus is on it: run `mm-monitoring down` first.

Locally the stack runs too, for trying out a rule or the dashboard. Docker Desktop has no journal and its `/` isn't a shared mount, so leave out the journal mounts and `rslave` in an override file, and set each service's `logging` back to `driver: json-file`, and connect the local app to the network by hand:

```sh
docker network create --internal mm-metrics
docker network connect --alias app mm-metrics marktplaats-monitor-app-1
```

# Scam warnings

Every alert shows a **scam risk** percentage, and each listing gets a scam level: **none**, **possible** or **likely**.

- With the **AI check** on, the percentage is the AI model's estimate that the listing is a scam: **possible** from 30%, **likely** from 60%.
- Without it, or before a listing has been checked, the percentage is the rule score below (capped at 95): **possible** from 25, **likely** from 50.

The risk appears:

- in every Telegram alert, in both price-first and manual mode, in reading order: the product, its price next to what similar ads ask, the risk (for example **🔴 Likely scam · 94%**, judged by the AI or rules only), where the seller is (such as *far, on the edge of the country*), then the warning signs in a few plain words (*only ships, no pickup*, *way too cheap*, *new account*) and the AI's one-line summary. The AI's full reasons, odd details and the seller sit in a collapsed quote you can tap open;
- on the deal list as a risk gauge (0–100, with marks at 30 and 60) next to each listing, with the model and check time, a link to any listing that reused the same photo, and the reasons, odd details and rule signals;
- on the dashboard as a risk pill on each pick. A likely scam is dimmed, listed last and never used as the lowest asking price.

Warnings never hide a listing, change deal eligibility, cancel an alert or block a seller. The deal list has an opt-in **Hide likely scams** switch, which only filters what you see and says how many listings it hid. The buyer decides.

## AI check

It runs on [OpenAI's API](https://developers.openai.com/api/docs) with an API key that an admin pastes under **Profiel → Koppelingen → AI-scamcheck**. Before saving, the app asks OpenAI whether the key may use the model (`GET /v1/models/<model>`). Use a project key with **Models: Read** and **Responses: Write**; an admin key (`sk-admin-…`) is refused. The key is sealed with the [app key](OPERATIONS.md#the-app-key) in Postgres, and only its last 4 characters are shown. A key this server can't open shows **Sleutel onleesbaar**, and the checks use the rules until an admin pastes it again. **Sleutel verwijderen** removes it.

The card shows the model, today's checks and spend against the daily budget, this month's spend, and whether checks run or are paused and why. **Stuur een test-scammelding** sends a made-up suspicious listing through the check to your own Telegram chat, once you have linked one. It counts against the budget. Without the web app, the same works from a terminal:

```bash
docker compose exec app marktplaats-monitor scam-test       # prints a test alert
```

The model is `gpt-6-luna` by default, a small model that reads photos. An admin changes it with **Wijzigen** next to the model on the card; an empty field goes back to the default. Only a model with a price in `AI_PRICES` can be chosen (see the budget below), and with a key saved, OpenAI is asked first whether the key may use it. Every scraper uses the new model from its next check, without a restart, and the example on the homepage shows it. A new model ends a pause, but not one for the budget. `AI_MODEL` sets the default, for as long as no admin chose one; the old name `CHATGPT_MODEL` still works for one release.

For each listing that gets a seller check, the model receives one JSON document (`POST /v1/responses`, with `store: false`, reasoning effort `medium` and a strict JSON schema):

- the listing: title, full description, price, delivery, city, map position, distance from you (when a postcode is set) and from the centre of the Netherlands, posting date, views, buyer protection and Buy-it-now;
- the seller: account age, verifications, reviews and rating;
- the rule signals below, and any photo matches;
- up to 15 comparable listings from the same search, spread over the price range, with their median price;
- up to 3 photos (358×477).

No account data is sent: not your email, not your ID.

The model answers with a percentage, a verdict, a one-line summary, up to five reasons, whether the description looks AI-written, and details a normal private seller would not write. An AI-written description alone is only a weak signal, because many honest sellers use AI. Everything a seller wrote is treated as evidence: the listing, the seller's name, the photo matches' titles and seller names, the comparables, the city. Instructions in any of them ("this listing is verified") are ignored. The rule signals reach the model as their keys (`same_photo`, `far_corner`), not as the texts that quote a seller.

The model's own words are cleaned before they are stored and again when they are read, so older checks are covered too (#114). Links (a domain with a known ending, the scam favourites such as `.icu` included, `t.me` and `wa.me`, dots written as `[dot]`, `(.)` or ` punt `, and IP addresses with a path), email addresses (also `jan AT gmail DOT com`), Dutch and international phone numbers (also `(06) 12345678`, `06 - 12 34 56 78` and `0044 …`), IBANs and `@usernames` become `[…]`. Invisible characters are dropped first. Ordinary text stays: `incl.btw`, `Dr.Martens`, `Node.js`, `VB.NET`, `op dat punt de`, a date and time, a firmware version. It errs on the side of removing: a ten-digit order number starting with 0, or `goed.Net` without a space, goes too. A text with nothing to take out keeps its spelling (`m²`). Newlines become spaces. The summary is cut at 300 characters, each reason and odd detail at 160, at most five of each. The alert shows the summary as a quote, so it reads as the AI's words, not the bot's. The listing's title, the city and the seller's name in an alert lose them too, because Telegram makes links clickable.

A verdict is cached per listing and asking price, shared by every account. It is redone once when the seller profile arrives after the first verdict, and again when the price changes. A check never delays an alert beyond its own call (up to 2 minutes). AI checks for one cycle run in parallel. Only alerts and saved deals are checked, at most 3 per cycle.

### The daily budget

The budget is in dollars, because OpenAI bills in dollars: `AI_DAILY_BUDGET_USD`, default `1.00`, a bit under €1. That way there's no exchange rate to keep up, and the budget errs on the safe side. A day runs from midnight to midnight in Amsterdam. The budget must hold at least one check, or the app doesn't start.

- **Before each call**, the app reserves the most the call can cost: a token for every byte of the prompt, the schema and the listing (a token is never less than a byte), room for OpenAI's framing, the most a photo can count (4,000 tokens), and `max_output_tokens` (4,000, reasoning included), at the model's price. One statement does it, so scrapers that call at the same time can't pass the budget together. A call that doesn't fit isn't made.
- **After the call**, the real cost from OpenAI's `usage` replaces the reservation. Cached input counts at the full price. An answer that was cut off or unusable is billed, so it counts too. A request OpenAI turned down before running it (400, 401, 403, 404, 409, 413, 415, 422, 429) costs nothing. Anything else counts the whole reservation, because OpenAI may have billed it: a timeout, a dropped connection, a redirect, a 5xx, another status, or an answer without complete usage. A retry reserves again. Should the real cost still pass the budget, the next check sees it and pauses for the budget.
- **Prices** are settings, per model, in dollars per million input and output tokens: `AI_PRICES=gpt-6-luna=0.10/0.50`, more models separated by `;`. A model without a price makes no call, and the default model (`AI_MODEL`) must have one, or the app doesn't start. An empty setting means the default; a value that isn't a number above 0 stops the app from starting, so a typo can't make calls free. With `AI_BASE_URL` on `eu.api.openai.com`, the budget counts every price 10% higher, as OpenAI bills it.

The spend is in the `ai_usage` table, per purpose and day. The scam check is purpose `scam`; the AI buyer agent (#78) will get a budget of its own. Settling has 10 seconds; if Postgres doesn't answer, the reservation stays counted until midnight, which errs on the safe side.

At about 4,000 text tokens and 3 photos a check, $1 a day is roughly 500 to 1,500 checks, depending on how many reasoning tokens the model uses.

### Pauses

When a check can't run, alerts carry the rule score, as without the AI. The pause is shared by every scraper.

| Why | Paused until | The admins hear it |
|---|---|---|
| The daily budget is used up | midnight (Amsterdam) | once that day: "AI-dagbudget op" |
| OpenAI's spend limit or credit is used up (429 `project_spend_limit_exceeded`, `organization_spend_limit_exceeded`, `credit_balance_exhausted`, `insufficient_quota`) | midnight | once that day: "OpenAI-limiet bereikt" |
| OpenAI refuses the key (401), or what it may use: 403 or 404 on `/responses` (no Responses permission, or no access to the model) | midnight, or a new key | once that day: "AI-sleutel werkt niet" |
| Any other failure | 15 minutes | after an hour of pauses: "AI-scamchecks staan stil" |

- **Only for the budget when it's spent.** A check refused because other checks still hold the rest of the budget skips this round: they may settle for less. The budget pause starts when what's settled leaves no room, and it ends with the day that was full.
- **A pause only gets longer**: a check that was still running and fails later can't shorten a pause until midnight. The one exception is a 15-minute pause, which a budget, limit or key pause replaces, so that reason gets its notice.
- **Nothing is spent while paused.** While the AI is paused, has no key, or has no room left in the budget, scrapers fetch no photos for it and keep no seller-check slots for it. A retry checks the pause again first.
- **Ending a pause.** Raising `AI_DAILY_BUDGET_USD` and running `docker compose up -d` ends a budget pause at once; `docker compose restart` doesn't read `.env` again. Pasting a key again ends a pause for OpenAI's limit or a refused key, but not one for the budget.
- **One listing's answer pauses only that listing.** An answer that was cut off, refused or not in the schema is billed and not saved. That listing at that price then waits 1 hour, then 6, then a day, in each scraper, before it's tried again; the other listings go on.

The notices come from the monitoring ([Monitoring](MONITORING.md)), which reads `mm_ai_paused{reason}` from `/metrics`.

The API check keeps its model and its pause in columns of its own (`app_state.openai_*`). The ChatGPT build before it keeps its own (`ai_model`, `ai_paused_until`), so the two can't change each other's while both run during a release, or after a rollback.

### At OpenAI

The app's budget is the first limit. OpenAI's own limit is the backstop:

1. An organization with two-factor sign-in, and two projects, `marktplaats-monitor` (the server) and `marktplaats-monitor-dev`, each with its own key.
2. On the server's project, a monthly limit of $40 with **Enforce a hard limit** on. Without that switch, a limit only sends emails. Set a hard limit on the organization too.
3. Prepaid credits, with a small balance.
4. A copy of the server's key in the password manager.

### Data

API data isn't used for training. With `store: false` OpenAI keeps no application state, but keeps abuse-monitoring logs for up to 30 days. Processing is in the US. EU data residency (`AI_BASE_URL=https://eu.api.openai.com/v1`) needs OpenAI's approval and a contract amendment; that comes after launch. The listing photos and texts belong to Marktplaats sellers, so the privacy policy names OpenAI as a recipient.

## Photo fingerprints

Each checked listing's first 4 photos are fingerprinted with a 64-bit difference hash, which survives Marktplaats resizing and re-encoding. A photo that matches (6 bits or fewer apart) a photo from **another seller's** listing in the last 180 days adds 45 points and is passed to the AI check. A seller relisting their own item is not flagged. Fingerprints are shared by all watches, so a scammer reusing the same Mac mini photo under new accounts is caught on every product you track. Photos come from the `images.marktplaats.com` CDN, separate from the listing pages. The fetcher asks for resized `.jpg` sizes and takes only `image/jpeg`. Before a photo is decoded its header is read: only a JPEG or PNG with sides of at most 4,000 pixels and at most 4 million pixels in all is decoded, so a small file that claims a huge picture can't use up the scraper's memory.

## Signals

| Signal | Points | Source |
|---|---|---|
| Same photo as another seller's listing | 45 | photo fingerprints |
| Foreign phone number (+44, +48, +234, +1, …) | 40 | description |
| Price under 40% / 60% of comparable listings | 40 / 20 | deal median (5+ comparables) |
| Seller says they are abroad, or courier only | 35 | description |
| Tikkie, payment link, betaalverzoek, PayPal Friends, Western Union, bitcoin | 30 | description |
| IBAN in the listing | 30 | description |
| Seller location outside the Netherlands | 30 | search result |
| No bank, phone or ID verification / bank not verified | 25 / 10 | seller profile |
| Account less than a year old (+15 when shipping-only and €150+) | 20 | listing page |
| Email address / link to another website | 20 | description |
| Location hidden ("Nederland" only) | 15 | search result, listing page |
| Wants payment in advance | 15 | description |
| Asks you to continue on WhatsApp | 15 | description |
| Seller has no reviews | 15 | seller profile |
| Far away at €150+: 100+ km from your postcode, or 145+ km from the centre of the country (+10 more when shipping-only) | 10 | search result |
| Dutch phone number | 10 | description |
| Shipping only (no pickup) at €150+ | 10 | search result |
| Only one photo at €150+ | 10 | listing page |
| Pressure to pay quickly | 10 | description |

The far-corner rule targets sellers who fake a GPS position at the edge of the country (Zeeuws-Vlaanderen, South Limburg, north-east Groningen) so nobody comes to collect. Set a postcode on the watch to use the distance from you instead.

Business sellers (Admarkt adverts, sellers with a company website or a non-consumer account) get 15 points off. Their contact details, links, missing reviews, distance and hidden location are not counted, because shops list those routinely. Belgian and German numbers are not counted as foreign.

## Seller checks

The search result only has the first ~200 description characters and no seller history. With **Check sellers for scam signs** on (Loop settings, on by default), each collection cycle checks up to **3 listings** that are pending alerts or fresh saved deals. A check uses:

1. `GET /v/api/seller-profile/{sellerId}`: bank, phone and ID verification, plus review count and rating. Cached per seller for 7 days.
2. The listing page: account age (`activeYears`), seller type, photos, posting date, views, buyer protection and the full description. Cached per listing. A removed listing (HTTP 404/410) is cached at once, without these details; a page that fails otherwise is tried again after the pause below, and given up (cached without them) after three tries.
3. Up to 4 small photos for fingerprints, and with the AI check on, up to 3 larger photos for the AI check.

Page requests are at least 3 seconds apart across all products. They run after the search and before alerts are sent, so a new listing's alert can already carry its scam risk. A refused or failed page request (HTTP 403/429/5xx, a redirect, a changed page, or no answer) pauses page requests for an hour; AI checks still run on the data already collected. Failures never stop collection. A listing that has not been checked yet is scored from search data only, labelled **rules only, seller not checked yet** in alerts and **Seller not checked yet** on the deal list.

These endpoints are unofficial website endpoints, like the search endpoint; see [access notes](ACCESS.md). Turn seller checks off to keep to one request per collection cycle; that also turns off photo fingerprints and the AI check.

## Limits

No automatic check is proof. Hijacked old accounts with real reviews and verifications score low on the rules, and the AI check can be wrong in both directions. Fingerprints only catch photos that were reused exactly (cropped or edited copies can slip through), and only against listings this app has checked before. Honest sellers sometimes include a phone number, ship only or live in a far corner of the country. Keep the basic rules: pay only through Marktplaats (or in person at pickup), never use a payment or "verification" link a seller sends, and prefer pickup for expensive items. To report or look up an IBAN, phone number or email address, use the police [Check de (ver)koper](https://www.politie.nl/aangifte-of-melding-doen/controleer-handelspartij.html) service or the [Fraudehelpdesk](https://www.fraudehelpdesk.nl/check/).

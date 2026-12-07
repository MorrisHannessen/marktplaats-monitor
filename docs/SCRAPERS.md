# Scrapers and proxies

## How the scraper works

The scrapers do every search: the services `scraper` (`scraper-1`), `scraper-2` and `scraper-3`. A scraper takes its work from Postgres: price checks first, then a watch someone asked to **Check now**, then the watch that has been due longest. A new or restored product joins the back of that line: with nothing waiting it is checked at once, and when the scrapers are behind it waits behind the products that were due before it (#105). It keeps 60 seconds between its own searches, claims a watch for at most 15 minutes (another scraper takes it over after a crash), and throws a check's results away when the watch's settings were saved or it was archived meanwhile. It queues the alerts; the web app sends them, one copy per alert even with several web copies.

## How many scrapers work

Every product is checked once per 5 minutes and a scraper searches once per minute, so one scraper keeps 5 products on time. The scrapers fill up in the order of their `SCRAPER_ID`:

- **As many work as the products need:** one for every 5 products that are switched on, and always one, for price checks and **Check now**. With 7 products, `scraper-1` and `scraper-2` work.
- **The others stand by.** They run and send their heartbeat, but take no work and send Marktplaats nothing.
- **A scraper that goes away gives up its place.** When its heartbeat has been missing for two minutes (the container is down, or cannot reach Postgres), the next one that stands by takes over.
- **A scraper that stopped itself, or waits after a failed search, keeps its place.** Its share is not checked until an admin resumes it, or the wait is over. Without a proxy of its own, the next scraper would send the same request from the same address right after Marktplaats refused it.
- **A refusal or a wait holds for the address, not for one scraper.** Every scraper records the address it searches from: its proxy (`scheme://host:port`) or `direct`. When Marktplaats refuses one, or asks it to wait, every scraper with the same address stops or waits too, also the ones that were working. Scrapers behind different proxies go on.
- **With more products than the scrapers that work keep on time,** every product is checked less often. Nothing fails: 20 products on 3 scrapers are checked every 7 minutes.

The scrapers that work take their work from one queue, so "full" is about how many work, not about which scraper checks which product; two scrapers never check the same watch. They get the work in the text order of their IDs, so `scraper-10` comes before `scraper-2`. A scraper counts as running while its heartbeat reaches Postgres (every 30 seconds; `marktplaats-scraper healthcheck` checks it for Docker). Searching shows as stopped when every scraper that works is stopped, and when none runs; **Check now** and price checks are refused then. The scrapers that stand by do not count for that, nor for when the next check comes.

Five products per scraper assumes a check takes less than a minute. The seller and AI checks of a product with many new listings can take longer, and a price check or **Check now** takes a turn too, so with exactly 5 or 10 products a check can come a little late.

The `once` command checks its watch whichever scraper runs it, also one that stands by.

## The Scrapers page

Admins have **Scrapers** in the sidebar, under Beheer. It shows:

- **Four figures:** how many scrapers work out of the ones that ran in the last week, how many products are on out of what the running scrapers keep on time, how often a product is checked now, and how many searches were made in the last 24 hours.
- **One block per scraper** with its 5 places: what it searches for now, when it searches again, that it stands by, that it stopped, or when it was last seen. A scraper that was killed in the middle of a check can show that check for up to 15 minutes, until its claim on the product runs out.
- **What they search for:** every account's products with their owner's email address and when they are due, and the price checks that wait or run. It lists at most 100 products.

**Hervat** on that page clears the stop reason of every scraper, like **Clear stop reason** in the product settings ([When a scraper stops](OPERATIONS.md#when-a-scraper-stops)).

## Running more scrapers

`compose.yaml` runs three. For a fourth, add a service like `scraper-3` with its own `SCRAPER_ID` (1 to 40 lowercase letters, digits and dashes, starting with a letter or digit) and its own `PROXY_URL`, and the same lines in `compose.prod.yaml`. To run fewer, take the service out of both files: `docker compose stop scraper-3` lasts only until the next `up`, which every deploy runs. A scraper that is gone shows on the page for a week.

The `once` and `search` commands register as the scraper they run as (`SCRAPER_ID`, `scraper` when it is not set), so for two minutes that one counts as running. Run them through Compose (`docker compose run --rm --no-deps scraper …`), which runs them as `scraper-1`.

When a scraper stops itself after an access error, see [When a scraper stops](OPERATIONS.md#when-a-scraper-stops).

To roll back to a release from before the scraper existed, stop the `scraper` service first (`docker compose stop scraper`): the older image has no `marktplaats-scraper`, and its own polling loop would search next to a newer scraper.

## Proxies

A scraper sends its Marktplaats requests (searches, listing and seller pages, photos) through the proxy in its `PROXY_URL`; OpenAI requests for the AI check go directly. For `scraper-1`, set `SCRAPER_1_PROXY_URL` in `.env`:

```dotenv
SCRAPER_1_PROXY_URL=http://user:password@proxy.example:8080
```

- **Formats:** `http`, `https`, `socks5` and `socks5h`; with either SOCKS scheme the proxy looks up the host names. Percent-encode special characters in the user name and password. `http` and SOCKS send the password unencrypted to the proxy, so use `https` for a proxy across the internet when it supports it.
- **Empty**, the default, means no proxy: the requests go straight from the server (or through `HTTPS_PROXY`, when set). Without proxies every scraper searches from the server's own IP address, so with more than 5 products on, the second scraper doubles the requests from it, and the third triples them from 11. Give every scraper its own proxy before that many products are on.
- **The other scrapers** have their own variables: `SCRAPER_2_PROXY_URL` and `SCRAPER_3_PROXY_URL`.
- **Logs:** `run` and `search` log which proxy they use (`scheme://host:port`), never its password. `run`, `once` and `search` refuse to start when `PROXY_URL` is not a valid proxy URL.
- **When the proxy fails:** a proxy that does not answer, or refuses, delays that scraper as a network failure does. The scraper's last error, which every account can see, says so without the proxy's address; a wrong password shows as HTTP 407 for an `http` or `https` proxy. A refusal from Marktplaats itself still stops the scraper.

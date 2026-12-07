# Price-first deals

## The buying rule

Enter a product and **Alert me at or below (€)**. That inclusive ceiling is the maximum **asking price**, not a search cap or a guessed bundle-adjusted price. Telegram alerts need a linked chat, and linking turns them on for products with a ceiling. Neither saving settings nor viewing deals starts monitoring.

There are two independent outcomes:

- **Price alert:** an eligible fixed-price listing at or below the ceiling, subject to existing notification filters, quiet-baseline rules, expiry and deduplication.
- **Saved deal:** an eligible listing at the ceiling, or a promising below-market candidate even above the ceiling. Saving works with Telegram disabled and on a quiet first check.

The shortlist is ordered by eligibility/freshness, then actual asking price ascending. Stated extras break exact price ties; they never subtract invented euros from a price. New price-first Telegram jobs are also processed cheapest-first. Existing manual-filter mode remains available.

## Discovery

`search.discovery` is `deals` (the default, including older settings without this field) or `manual`. Each successful price-first check advances a persistent six-window cycle:

1. Newest, first page.
2. Cheapest, first page.
3. Newest, first page.
4. Cheapest, second page.
5. Newest, first page.
6. Cheapest, third page.

There is still **one source request per check**, with the same shared gate, watch cooldowns, retry delays and stop states. Failed checks retry the same window. The cycle does not create a different baseline or duplicate the same listing ID. Restarting preserves the cursor. Manual mode honors the configured sorting and offset.

Search price bounds, category, location and advanced parameters still apply if explicitly set. The alert ceiling is never copied into the search price cap, allowing more expensive but relatively attractive deals to be collected. Changing the saved search filters starts a separate shortlist; historical observations are kept.

For a PS5-console watch without an explicit category, cheap sweeps use the previously observed PS5 console category (parent 356, child 2954) to reduce accessory/game noise. Newest sweeps stay broad to retain miscategorised consoles and bundles. Explicit category choices and accessory searches are not overridden. Other families do not use guessed category IDs.

This is bounded discovery, not an exhaustive crawl or a guarantee of finding the cheapest listing on the site. Fast-moving ads, listings outside these windows, query wording, and upstream sorting/filter behavior can cause misses. The endpoint is still unofficial; no new permission or polling allowance is implied. See [access notes](ACCESS.md).

## What counts as eligible

Local deterministic rules analyze the title and description. They do not call an AI service or inspect listing images. Separate [scam warnings](SCAM.md) may fetch a few listing and seller pages, but never change eligibility. They recognize PlayStation 5/4, Xbox Series and Nintendo Switch families. A more specific version in the search phrase is a requirement, not a ranking bonus.

- Model/version, disc/digital and storage are extracted conservatively from title wording. Unstated versions stay **unspecified**, rather than assuming an original model or a disc drive.
- Every product watch checks the main item in the title, before inclusion clauses such as **with**, **met** or **+**. A name appearing only in the description or as accessory compatibility does not confirm that the requested product is for sale. Common games, cases, chargers, batteries, lenses, parts and packaging are treated as separate products unless explicitly requested by the watch. Genuine product-plus-accessory bundles remain eligible; explicit accessory-only descriptions and exclusions of the requested product take precedence.
- Console titles also need recognizable hardware wording. A game title ending in **PS5**, **PS4**, **Xbox Series X** or **Nintendo Switch** is not a console listing. Unknown titles are held for review without relying on a list of known games, price alone or seller categories.
- Explicit controller/game counts and some accessory mentions are displayed as seller claims. Inclusion clauses in descriptions can contribute bundle hints. Compatibility text cannot upgrade the console model.
- Bid listings (**Bieden vanaf € X**, **Bieden vanaf € 0** and **Bieden**) pass the same product checks and show in a product's deals, marked **Bieden** and after the buy-now ones: never saved, alerted or compared, as their amount is only where bidding starts. Those in reach (with a max: a start at or under it, or a low start: none, under €25, or under half the usual fixed price) show with the saved deals and are counted apart; each says whether its start is low, whether it was just listed (first seen in the last 24 hours, after the product's first round of searches) and, when a listing page was read in the last 6 hours (the price checker), its bids.
- Missing/zero fixed prices, obvious wanted/rental/instalment adverts, damaged/untested hardware, account offers and accessory-only/game/packaging ads are excluded from automatic console alerts and shortlist saves. Reserved ads are labelled and included in deal picks by default. Each product has a **Show reserved listings** toggle; turning it off excludes reserved ads from its deal picks and comparisons and leaves them in **Needs review**. **Skip reserved alerts** independently keeps Telegram quiet for reserved ads and is on by default.
- Console asking prices of €25 or less are held for review. With enough comparables, prices below 40% of the peer median are also held for review, not called a verified bargain or a scam.

These are explainable heuristics, not proof of condition, authenticity or seller trust. They can miss misleading wording and conservatively reject legitimate ads. A console whose title omits its exact version can still meet a price target, but gets a warning and no version-specific market estimate. Other product searches use the shared product/accessory and price checks, but do not get console-level model intelligence or complete recognition of every product type. Explicit accessory and game watches remain supported. Manual-mode notifications retain their configured keyword/price rules; the product checks apply to all deal views and price-first alerts.

## General bargain comparison

A candidate needs **at least five other distinct listing IDs** for the same explicitly stated model, edition, storage label, condition bucket and extracted bundle hints. New/sealed, used/working, refurbished and unspecified condition claims are kept separate. Unspecified versions/editions are not pooled with known ones. Comparisons are scoped to the same watch and saved search, use each ID's latest observation from the last seven days, and exclude promoted and otherwise ineligible listings. Reserved listings participate only when **Show reserved listings** is enabled for that product.

The candidate itself is excluded from its median. A price at least **15% below that median** qualifies for automatic saving, unless the extreme-low-price review guard applies. Under five peers: no median or bargain claim. This measures observed asking prices, not completed sales or an independent appraisal; selection bias, reposts and inaccurate seller descriptions remain limitations. Separate listing IDs are not proof of separate sellers.

Only observations seen in the last **30 minutes** can appear in Saved deals or active candidates. Older observations move to **Needs review** as **Not recently seen** while their saved history remains stored. This removes likely expired ads quickly without making extra requests to individual seller pages. Absence from rotating result windows still does not prove that an item sold, and an advert can expire immediately after a successful observation. Shipping, fees, pickup travel and unlisted defects are unknown and excluded from the displayed price.

## Persistence and alerts

`deal_listings` retains search-scoped latest observations, first/last-seen timestamps, the lowest observed fixed price, and the first shortlist-save reason/time. Saved entries survive restarts, price increases and later warnings. Previously saved listings now identified as the wrong product move out of **Saved deals** into **Needs review** immediately on local reassessment; their original save timestamps and reasons remain stored. This requires no new source requests, database deletion or alert replay. Original product IDs, existing history, credentials, settings and outbox records are not removed or reinterpreted as newly discovered listings.

Older product history is not automatically assigned to the current search because historical search membership was not recorded. Listings enter the new assessment history when seen again. Updating the target re-evaluates already observed candidates locally; it does not replay old Telegram alerts or advance discovery.

In price-first mode a known listing crossing from above to at/below the target triggers an alert even for a one-cent drop, independent of the optional minimum-drop setting. Repeated observations and oscillations back to the same target-crossing price are deduplicated. Other repeat price-drop alerts still require the explicit price-drop option. First-check alerts remain off by default.

Before delivery, the current stored listing is checked again for price, condition/eligibility, target, search identity and expiry. There is no extra live seller-page availability check. Delivery retains the existing at-least-once semantics: a timeout after Telegram acceptance can cause a duplicate.

## API and bounded evaluation

`GET /api/watches/{id}/deals?view=saved|all|review&offset=0` is read-only and never contacts Marktplaats or Telegram. Responses contain up to 30 ranked rows. `all` means currently observed eligible candidates, while `review` contains excluded or no-longer-recent listings. `saved` contains only recent, correctly matched saved deals, then the bid listings in reach; older saved history remains available in `review`. Counts follow the same rules.

Evaluation uses at most the 5,000 most recently seen retained observations per search. The response/UI reports truncation when that cap is reached. Older records remain in the database. Comparator groups are sorted once, then use a leave-one-out median without sorting again for every candidate.

Each web copy keeps a product's assessed list for 15 seconds, at most 20,000 deals over all products, so paging, reloads and `get_updates` don't assess it again (#111). A finished check of the product, or a change of its settings or the deal rules, makes a new list at once. An account assesses at most 30 lists a minute that the copy doesn't hold; past that `GET /api/watches/{id}/deals` answers `429 web.too_many_reads` with `Retry-After: 60`. Price histories (`/history`) are limited to 60 a minute per account, with `429 web.too_many_reads` and a `Retry-After` of the seconds until one fits. These limits are per web copy.

## Deal rules (Dealregels)

The numbers and word lists above are the defaults of `config.DealRules`. An admin changes them on the **Dealregels** page under Beheer; they hold for every product. Each save is a new row in `deal_rules` (migration 00022), so the page lists the last saves and can put one back; no row means the defaults. Scrapers read the rules when they claim a product and the web app when it loads one, so a save holds from each product's next check. Saved deals are not taken back.

| Rule | Default | What it does |
|---|---|---|
| Telt als prijs | Vaste prijs | **Bieden vanaf** adds "Bieden vanaf € X" above the fake price as a price: in the market, for the max, good deals and alerts. "Bieden" without an amount never counts. |
| Nepprijs tot | €25 | A console at or under it, and a bid that starts there, is no price. |
| Vergelijk op | Precies | **Precies** groups as described above. **Model · Staat** groups on the model and the condition only: Marktplaats's condition label first (Nieuw; Zo goed als nieuw and Gebruikt together; Refurbished; Niet werkend in no group), else the seller's words. A PlayStation's Slim, original and unnamed version are one group, a Pro apart, an unnamed edition counts as disc. A product that is no console is one group per condition. |
| Minimaal vergelijkbaar | 5 | Other listings a market price needs. |
| Goede deal vanaf | 15% | Under the market by at least this much is a good deal. |
| Te mooi om waar te zijn | 40% | Under this share of the market is held for review. |
| Accessoires | all 21 kinds on | A kind switched off no longer leaves a listing out, also as the only extra in a console's title ("PS5 DualSense controller" with controllers off); own words are one more kind. |
| Gezocht, Defect, Huur | the old patterns, as words | Gezocht has two lists: words in the title (gezocht, inkoop, we buy…) and phrases anywhere (ik zoek, op zoek naar…). Defect and Huur: anywhere; "geen defect" and the like don't count. Words are letters, digits and spaces, matched as whole words. |
| Topadvertenties | Niet meetellen | Counting them puts promoted listings in the market; they are never a deal themselves. |
| Goedkoopste ronde | Aan | Off: every search is newest first. |
| Nog te koop | 30 min | How recently a listing must have been seen to count as on sale. |
| Biedkans | 14 days, 12%, never under 70% | The dashboard's Biedkans, sent to it in the deals view. |

`POST /api/admin/deal-rules/try` runs the rules that hold and the page's draft over one product's stored listings of the last 7 days, as if all were on sale now, and counts what each rule does (`deals.TryRules`). It reads only what is stored: no search, save or alert. One trial runs at a time; the page sends the next one when the last answered, and shows only the answer for its newest draft. The price checker keeps its own reading and does not follow these rules.

## Verification

The Go regression suite covers rejection cases across product types, real game-title false positives, explicit accessory searches, bundle preservation, moving legacy mismatches to review without losing history, excluding wrong products from comparables and queued alerts, explicit versions, bundle hints, sample size, leave-one-out medians, outlier review, price-first ordering, independent watches/searches, reopen/staleness, target crossings, settings reassessment, cheapest-first delivery, updated condition, discovery rotation/retry and read-only API validation. Existing tests continue to cover manual-filter compatibility. React tests cover target entry, saved deals, review selection, error/retry and late-response isolation.

An opt-in `TestDealBrowserPreview` fixture serves synthetic listings from a temporary database with a fake searcher. It never runs a monitor, accesses the real volume, or sends Telegram messages.

Console naming references: [PlayStation console overview](https://www.playstation.com/en-ca/ps5/), [PS5 Pro announcement](https://blog.playstation.com/2024/09/10/welcome-playstation-5-pro-the-most-visually-impressive-way-to-play-games-on-playstation). These establish distinct hardware families, not used-market values; the app never hardcodes retail or resale valuations.

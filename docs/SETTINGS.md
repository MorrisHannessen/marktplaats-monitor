# Watch settings reference

Every product watch has its own settings: what to search, when to alert, and how often to check. The web UI edits them (see the [user guide](USER-GUIDE.md#product-settings)); the fields below are the same JSON fields the [settings API](API.md) uses and `config/config.json` contains, except the Koopregels at the end, which have their own API and are not in `config/config.json`.

Settings are stored in Postgres, one column per setting, in the `watches` table; the [Koopregels](#koopregels-the-ai-buyers-limits) are one JSON column there. `config/config.json` only holds the settings the scraper's `search` command uses without `-watch`; no product is made from it. Deleting the database volumes also deletes settings, credentials and history.

## Search settings: what to fetch from Marktplaats

| JSON field under `search` | Meaning / upstream parameter |
| --- | --- |
| `query` | Product text, such as `ps5`, `steam deck` or `bicycle` → `query` |
| `include_reserved` | Show clearly labelled reserved ads in this product's deal picks; default true |
| `parent_category_id` | Top-level category → `l1CategoryId`; `null` for any |
| `category_id` | Child category → `l2CategoryId`; requires its parent |
| `postcode` | Dutch postcode, e.g. `1011AB`; empty for no location filter |
| `distance_meters` | Radius in meters → `distanceMeters`; requires postcode |
| `min_price_eur` | Lower search price → `attributeRanges[]=PriceCents:...` |
| `max_price_eur` | Upper search price → the same price range |
| `discovery` | `deals` alternates newest/cheapest windows; `manual` uses the sorting and offset below |
| `sort_by` | Manual mode: `SORT_INDEX` (date), `OPTIMIZED`, `PRICE`, or `LOCATION` (requires postcode) |
| `sort_order` | Manual mode: `DECREASING` or `INCREASING` |
| `limit` | Results per request, 1–100; default 50 |
| `offset` | Manual-mode starting result offset; price-first mode rotates its own windows |
| `attribute_ids` | List of numeric condition/category attribute IDs → repeated `attributesById[]` |
| `attribute_keys` | List of category attribute strings → repeated `attributesByKey[]` |
| `attribute_ranges` | Additional numeric attribute range strings → repeated `attributeRanges[]`; use the price fields for PriceCents |
| `offered_since` | RFC3339 timestamp such as `2026-08-30T10:00:00Z`; converted to `offeredSince:<Unix milliseconds>` |
| `extra_params` | Additional query parameters as arrays of strings, for endpoint options not covered above |

Both category levels are needed for a PS5 console search: parent `356`, child `2954`. Sending only the child category was ignored by the website in live testing; this app rejects that configuration. Category membership is not a condition or authenticity guarantee.

`extra_params` uses a structure such as `{"someFilter":["value1","value2"]}`. These values are URL-encoded and sent only to the fixed Marktplaats search endpoint. They cannot override the named settings. This makes additional parameters configurable without code edits; it does **not** guarantee that arbitrary or obsolete parameter names are supported upstream. The endpoint can ignore or change filters. Category-specific attribute IDs and keys need to match the chosen category. Do not put secrets in search settings: the API returns them to the product's account.

## Notification settings: which fetched products trigger Telegram

| JSON field under `notifications` | Meaning |
| --- | --- |
| `enabled` | Send Telegram alerts. Needs the account's own linked chat; linking turns this on for products with a max price |
| `min_price_eur` | Notify only at or above this amount; useful to exclude implausibly low placeholders |
| `max_price_eur` | Notify only at or below this amount; your deal ceiling |
| `allowed_price_types` | Default `["FIXED"]`; optionally add `"MIN_BID"` for minimum bids, which are clearly labeled |
| `include_keywords` | Every keyword must appear in the title or description; case-insensitive substring matching |
| `exclude_keywords` | Reject if any keyword appears in the title or description |
| `exclude_reserved` | Skip Telegram alerts for reserved listings; default true. Reserved deal visibility is controlled separately per product. |
| `exclude_promoted` | Skip promoted listings; default false |
| `notify_on_price_drop` | Re-alert on qualifying price drops for an already saved ID; default false |
| `min_price_drop_eur` | Required cumulative reduction from its saved alert price reference; default €5 |
| `max_alert_age_minutes` | Discard delayed alert jobs older than this; default 60 minutes |

Minimum and maximum notification prices are **inclusive**. Search bounds and notification bounds are independent: you can fetch up to €400 but notify only between €100 and €250. Those amounts are illustrative, not chosen deal thresholds or market-value estimates. Missing prices, `FAST_BID`, and description-only prices never satisfy notification rules. A `MIN_BID` is an opening bid, not a guaranteed purchase price.

## Loop settings

| JSON field under `monitor` | Meaning |
| --- | --- |
| `enabled` | Start the loop alongside the web server; false by default |
| `interval_seconds` | Normal interval between request starts; default 300, minimum input value 60 |
| `notify_existing_on_first_run` | Alert on the initial search baseline too; false avoids a burst of old results |

Neither 60 nor 300 seconds is a verified Marktplaats allowance. Cooldowns and server retry instructions take precedence. Multiple watches stay active concurrently, but each scraper searches for one at a time, with at least 60 seconds between its searches, plus each watch's own interval. This is an app safety setting, not a published allowance. The watch due longest runs first; a requested **Check now** and a price check take turns with it. For example, with one scraper ten watches cannot all run every minute: each may wait roughly ten minutes or more. One result window is fetched per watch cycle; the app does not crawl multiple pages automatically. All results in the window are inspected, even after encountering a known ID. Promoted listings and busy searches can cause results outside that window to be missed.

Changing search parameters makes a new quiet baseline; product IDs remain deduplicated within that watch. Baselines, latest prices, price-drop references and alert jobs are separate for each watch. The same listing can therefore alert in two overlapping watches; one watch never suppresses or cancels another's alerts. Existing IDs update their latest details but do not generate a second new-item alert. Enabling notifications later does not backfill alerts for IDs seen while they were disabled. Editing only notification rules applies to future new items/eligible price drops, not every already known item.

## Koopregels: the AI buyer's limits

The Koopregels (#76) say per product what the AI buyer may do on its own; everything outside them is a question to the user. With nothing set they are off, and the AI does nothing. Existing products got them off. Only admins can see and set them, for their own products ([API](API.md#koopregels-admins)); removing an admin switches their Koopregels off, as it does message drafts, and a save checks that the account is still an admin. #78 must also check the role, because a rollback to the previous build removes an admin without switching the rules off. Nothing enforces them yet (#78, #83). The [user guide](USER-GUIDE.md#buying-rules-admins) shows where they are set: the editor's Koopregels tab and a card on Profiel.

They are stored as JSON with a `version`: per product in `watches.buy_rules` (`config.BuyRules`), per account in `buyer_accounts` (`config.BuyerAccount`). Every rule is checked in every mode, so saved rules can always be switched on. Text may hold no line breaks or other control characters.

| JSON field | Meaning | Default |
| --- | --- | --- |
| `mode` | `off`, `ask` (ask me everything) or `auto` (automatic inside the limits). `auto` needs `price.max_cents` and pickup or shipping on | `off` |
| `price.opening` | The opening bid: `percent` of the asking price, or a range of the price checker: `lowball` (60–75% of the common price), `good_deal` (75–90%) or `fair` (90–100%). The bid is the low end of the range. Without a common price there is no range, so the AI asks | `good_deal` |
| `price.opening_percent` | With `percent`: 30–100 | 80 |
| `price.max_cents` | The most it may pay, up to €100,000; `null` for none | `null` |
| `price.step_cents` | What it bids up in, €1–€1000 | 500 (€5) |
| `bid_listings.allowed` | May it bid on listings that ask for bids | false |
| `bid_listings.max_cents` | The most it bids there, at most `price.max_cents`; `null` is `price.max_cents` | `null` |
| `pickup.allowed` | May it plan a pickup | false |
| `pickup.max_km` | How far, 1–300 km from the product's postcode, as Marktplaats reports it. Without a postcode the distance is unknown, and the AI asks | 25 |
| `shipping.allowed` | May it order with shipping | false |
| `shipping.max_cost_cents` | The most shipping may cost, up to €1000 | 1000 (€10) |
| `shipping.only_with_buyer_protection` | Only with buyer protection | true |
| `pay_without_yes` | May it pay without a yes. Needs shipping on and a spend cap on the account | false |
| `scam.stop_from` | From which scam verdict it never acts on its own: `possible`, `likely` or `percent` | `possible` |
| `scam.stop_percent` | With `percent`: 1–100 | `null` |
| `negotiations.max_open` | How many negotiations may be open at once for this product, 1–10 | 1 |
| `negotiations.stop_others_on_deal` | Stop the others when one is agreed | true |
| `tone` | A short note on how to write, such as "kort en vriendelijk", up to 200 characters | empty |

The scam verdict comes from the [scam check](SCAM.md): "possible" starts at 25 points for the rules and at 30% for the AI, "likely" at 50 points and 60%. So `possible` and a percent are not the same thing.

Per account:

| JSON field | Meaning | Default |
| --- | --- | --- |
| `first_name` | The name the AI signs with, up to 40 characters | empty |
| `pickup_times` | When a pickup is possible: up to 21 slots such as `{"day": "sat", "from": "10:00", "to": "16:00"}`, `day` one of `mon`…`sun` | none |
| `spend_cap_day_cents` | The most it may pay without a yes per day, up to €100,000; `null` for none | `null` |
| `spend_cap_week_cents` | The same per week, not lower than per day | `null` |
| `phone` | The user's own Dutch phone number (06…, +31 or 0031 and nine digits), never sent to the AI: the guard holds a message that names it until the user says yes (#151) | left out |
| `street` | The user's street and house number, such as `Dam 12`, up to 80 characters; guarded the same way | left out |
| `postcode` | The user's postcode, stored as `1012 JS`; guarded the same way. The town isn't asked: naming it is normal at a pickup | left out |

`phone`, `street` and `postcode` are stored apart from the other settings (`buyer_accounts.own`, migration 00038), so a build before #151 ignores them on a rollback.

Paying without a yes needs a spend cap, both ways round: a product can't switch it on without a cap, and the caps can't both be cleared while a product pays without a yes. Archiving a product switches its Koopregels off, paying included, and deleting the account switches them off on all its products, archived ones too; restoring keeps them off.

On the Koopregels tab, leaving **Automatisch** switches paying without a yes off, because it only works with Automatisch. That is a rule of the screen only: the server stores `pay_without_yes: true` with `ask` too (an API client can send it). #78 must read it only when the mode is `auto`.

**The JSON is a contract.** A negotiation keeps a copy of the rules it started with (#77), so:

1. Every change to the JSON bumps the version (`config.BuyRulesVersion`, `config.BuyerAccountVersion`): a new field, a renamed or removed one, a new value, or a changed meaning.
2. Reading stored rules (`config.ReadBuyRules`) fails when the version is missing or newer than the build knows, when a field is unknown at a known version, named in other letter case or twice, null where it can't be, missing from rules that are on, or when the rules fail validation. Then the rules are off. Only rules that are off may leave fields out.
3. A copy is the full rules as read, never the stored column, which for a product never saved holds only `{"version": 1, "mode": "off"}`.
4. A field added later has a default that is the safe choice. Changing a default is a change to the JSON too.
5. `internal/config/testdata/buy_rules_v1.json` is a full example of version 1 that must keep reading back the same.

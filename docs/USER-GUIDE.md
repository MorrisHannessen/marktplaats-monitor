# User guide

How to use the web app. The [settings reference](SETTINGS.md) explains every watch setting, and [Telegram alerts](TELEGRAM.md) how to link your chat and set up the bot.

## Signing in

Sign up with your email and a password of at least 10 characters: the app emails a 6-digit code, and the account exists once you type it, or click the link in the email (in another browser, that asks for the password you chose). Or sign in with an existing account. The app then keeps a one-year session in an HttpOnly cookie stored hashed in Postgres, so sessions survive container restarts and work on every copy of the web app. All data and action routes return 401 without a valid session; only the static app shell, the health check, and the sign-in, sign-up, password reset and email change link endpoints are open. Forgot your password? **Vergeten?** on the log-in page emails a link to choose a new one; it works for an hour, once, and ends every session of the account. Wrong passwords are answered after a one-second delay, and five failures from one IP address (for IPv6, one /64; and 30 from one /48) lock sign-in for a minute (a right password doesn't wipe the wrong ones before it, and they are forgotten after a quiet quarter of an hour); one IP address can start five sign-ups an hour, and one email address gets at most three codes an hour. Both counts are kept in Postgres. Use **Uitloggen** in the header to end a session early; delete the rows of the `sessions` table to force everyone out.

While email is off on the server ([Email off](OPERATIONS.md#email-and-password-reset)), nothing is emailed: sign-up makes the account at once, without a code, and **Vergeten?** and changing the email address are gone until email is back. For a forgotten password, ask through **Contact**.

The email address in the header opens the **account page**: change the password (the other browsers are signed out), sign out everywhere else (**Overal uitloggen**), change the email address (through a link to the new address; the old one gets a link to change it back for 7 days, which signs everyone out and asks for a new password), or delete the account. Deleting stops the product and signs out everywhere, but keeps the data: signing in again within 30 days offers **Account herstellen**, which brings the product back, paused. After 30 days it can't be restored by signing in; ask through the contact form. An account stays signed in on at most 20 browsers: signing in on a 21st signs out the one you signed in on longest ago. An admin deletes nothing here: `remove-admin` on the server comes first.

A new password, a reset, **Overal uitloggen**, changing the email address back and an admin's **Uitloggen** also end everything someone with your session could have set up: your AI keys, the apps you let in, and the Telegram link (the chat is told; link it again on the dashboard). **Overal uitloggen** also stops an email change that is still waiting. Making an AI key, letting an app in (**Toestaan**), linking Telegram and setting a first password ask **Eerst even: ben jij het?** unless you signed in in the last 10 minutes: type your password, or, for an account without one, the code we email you. After that it doesn't ask again for 10 minutes.

A new account is a normal user: it follows one product at a time and sees only its own. Adding another offers to replace it (**Vervang …**), and **Ongedaan maken** right after swaps back, starting the old product again if it was on. An admin, shown with **Beheerder** next to the email, tracks as many products as it wants and manages the shared connections under **Profiel → Koppelingen**. On **Gebruikers** it sees every account and can sign another one out everywhere, send it a reset link, block it or delete it ([the Gebruikers page](OPERATIONS.md#the-gebruikers-page-users)). Only the [`make-admin` command](OPERATIONS.md#roles) on the server can make an admin.

## Dashboard

**Dashboard** is the default home. The sidebar has **Dashboard**, **Producten**, **Prijschecker** and, for admins, **Gebruikers**; on a phone the bottom bar has **Dashboard**, **Producten** and **Profiel**, and the rest is in the ☰ menu. A product's deals are on its own page, opened from Producten. Choose a large product button to see its price and monitoring status, then up to three eligible, unreserved, unpromoted saved fixed-price picks observed within the last 30 minutes. The lowest shortlisted asking price is compared with your target and a comparable-listing median when supported; missing comparisons stay explicit.

Dashboard prices and within-target counts read locally saved observations. **Refresh overview** reloads local data without making new Marktplaats requests. Counts may exceed the three displayed picks. **View all deals** opens the selected product's detailed shortlist.

## Products

Select **Add product** from Dashboard or Products and follow the three-step setup: product and target price, optional area, then review and cadence. New products start paused. **Products** retains the full management controls: independent **Start** or **Pause**, one-shot checks, **Edit**, and archive/undo. Active products appear first; paused products remain below. You can configure up to 50 watches.

Every account links its own Telegram chat, on the dashboard or in a product's Notifications tab; admins manage the shared bot under **Profiel → Koppelingen → Telegram-bot**. Alert rules remain independent. Messages include the watch's search phrase so you can tell which product triggered them.

**Archive** hides a watch and cancels its pending alerts without deleting history. The immediate **Undo archive** action restores it paused. Archived watches remain in the database; the restore API accepts their ID and revision after a page reload. Archiving one watch never pauses or changes another.

## Product settings

New products use the guided setup. Editing a product provides three tabs, and a fourth for admins:

1. **Search** — product text, category, price bounds, postcode/radius, sorting, plus advanced API parameters.
2. **Monitoring** — whether a new search should alert on its first baseline, and how checking works.
3. **Notifications** — your Telegram link, alert price bounds, required/excluded phrases, price types, reserved/promoted filters, price drops and expiry, and message drafts.
4. **Buying rules** (admins) — what the AI buyer may do for this product; see [Buying rules](#buying-rules-admins).

A product's saved deals are on its own page: tap its card on **Products**.

Select **Save changes** to persist and apply the form without restarting Docker. Linking or unlinking Telegram applies straight away. Unsaved edits disable those buttons and the start/check controls; **Reload saved** discards the settings draft. Leaving with unsaved edits, on the account page too, asks first, also with the browser's Back and Forward. Conflicting writes from another tab are rejected instead of overwriting newer settings. The status sidebar updates automatically without replacing your draft.

Prices use decimal euros and are converted exactly to integer cents internally. Empty optional bounds mean no limit. Invalid inputs are rejected with feedback; the last valid settings remain active. Search radius is entered in kilometers in the UI and stored as meters.

A save applies at once. A check a scraper is running meanwhile finishes, but its results are thrown away, and a requested check that has not started is cancelled. A save waits only for an alert that is being sent; a message already accepted by Telegram may still arrive, and no further alert goes out under the old settings. Saving does not clear cooldowns or source access blocks. Pausing stops new checks the same way; pending alerts remain subject to expiry and rules when monitoring resumes.

## Buying rules (admins)

The buying rules (Koopregels, #76) say what the AI buyer may do on its own. Only admins see them, for their own products, and the AI buyer does nothing with them yet (#78); the screen says so. The fields and their limits are in [Settings](SETTINGS.md#koopregels-the-ai-buyers-limits).

- **Per product**, on the editor's **Buying rules** tab: **Off** (it does nothing), **Ask me everything** (it suggests, you say yes or no) or **Automatic** (within the limits, without asking), then the opening bid, the most it may pay and the step it bids up in, bid listings, pickup and how far, shipping and its cost, paying without a yes, the scam level from which it never acts on its own, how many negotiations at once, and how it writes. While the rules are off, the limits below rest. **Automatic** needs the most it may pay and pickup or shipping; the screen says what's missing as soon as you pick it. The tab has its own **Save** and **Reload**: saving the product doesn't save the rules, and leaving with unsaved rules asks first.
- **Paying without a yes** only works with **Automatic**, shipping on, and a spend cap. Without a cap, **Set a cap** opens a small sheet over the rules: the caps save there, and your unsaved rules stay. With a cap, the rules show it with **Change**.
- **Per account**, on **Profile → Buying rules**: your first name (the AI signs with it), the times a pickup is possible (at most 21), and the spend cap per day and per week. A cap can't be cleared while a product pays without a yes; the error names those products.

Amounts are euros, such as 12,50 or 12.50; an empty amount is no limit. Something that isn't an amount is refused rather than read as no limit. If the rules were saved somewhere else meanwhile, saving is refused and your draft stays: **Reload** shows what's saved.

## Finding good deals

Enter the product and **Alert me at or below (€)** on the Search tab. Leave **Price-first discovery** selected. The collector alternates newest listings with three cheapest-result windows, one request per check, without increasing the configured request rate. The target is not a search cap: more expensive but relatively attractive listings can still be saved.

Tap a product card on **Products** to open its saved deals. Actual asking price comes first; seller-stated console version, storage and extras explain the listing. Obvious accessories, damaged/untested consoles, bids and suspicious prices are held in **Needs review**. Listings not observed for 30 minutes leave Saved deals and active candidates; their retained history moves to Needs review. Reserved listings appear with a label by default and can be hidden per product with **Show reserved listings**. General bargains are saved above your ceiling only with at least five comparable recent listings and a price at least 15% below their median. No unsupported market estimate is shown when evidence is sparse.

Every product watch checks what the listing is actually selling: a PS5 game, phone case or camera lens should not qualify just because it mentions the console, phone or camera you want. Real product bundles and explicit accessory searches remain supported. Previously saved wrong-product matches move to **Needs review** when you refresh deals, with their history preserved. These text rules are conservative and cannot identify every misleading advert.

Saving deals works with Telegram off. Target alerts require a linked chat and **Send alerts**; price drops crossing the target are included automatically. Existing monitoring/alert enable states are preserved. Old history stays intact; new deal assessments begin when listings are next observed. These are asking-price heuristics, not verified sales, availability or total delivered costs. See [the deal rules and limitations](DEALS.md).

### Scam warnings

Every alert carries a **scam risk** percentage. Rules score common Marktplaats scam signs: payment or contact outside the platform (Tikkie, IBAN, WhatsApp, foreign numbers), sellers abroad, hidden or far-corner locations with shipping only, prices far below comparable listings, new, unverified or review-less accounts, and photos already used by another seller (photo fingerprints). Once an admin pastes an OpenAI API key (**Profiel → Koppelingen → AI-scamcheck**), an AI model (`gpt-6-luna` unless an admin picks another model with **Wijzigen** on the AI card) also judges each alert and saved deal from its full data, photos and comparable listings, and its percentage becomes the shown risk. It works within a daily budget; once that's used up, alerts carry the rule score until midnight. Suspicious listings get a **Possible scam** or **Likely scam** warning with reasons in Telegram alerts, the deal list and the dashboard. Nothing is hidden or blocked. **Check sellers for scam signs** (Loop settings, on by default) looks up account age, reviews, verifications and photos for up to 3 alert or saved-deal listings per check, cached. See [scam rules, requests and limits](SCAM.md).

## Price checker

Open **Price checker**, type any product (ideally including its model and storage), or select a tracked-product shortcut, then choose **Check prices**. The checker makes one explicit search for up to 100 recent Marktplaats listings without the watch's price ceiling or location filters. The web app queues it and the next free scraper runs it before any watch, in its next request slot, so it usually takes up to a minute; the page waits for the result. When several checks queue up, every other slot goes to a watch. A check that no scraper finished within three minutes fails with a retry message, and while every scraper is stopped none can be started. Each account runs one check at a time, and at most 20 an hour. It does not create a watch or queue alerts or messages; the listings it found are kept in MongoDB like those of any other search.

Short names work: "ps5" and "playstation 5" are the same search. Consoles are grouped by version only (for example **PS5 Slim · Disc**, **PS5 Slim · Digital**, **PS5 Pro**), with one **Versie onbekend** group for listings that don't say which version they are; it gets a price too. Other products are grouped by the tier and memory/storage the title names. The condition and what comes with a listing don't split groups: each listing shows them as tags ("2 controllers", "3 games"). Fixed prices and "Bieden vanaf" amounts both count; "Bieden" without an amount is listed but not counted, and so is a "Bieden vanaf" start of € 25 or less, or below half the median of five or more fixed prices. Duplicate, unrelated, damaged and reserved listings are excluded; promoted listings count like any other. Within each group, prices outside the 1.5-IQR fences are excluded, and at least five listings with an amount are required. The usual price shows the middle 50%, with the median, and the listings below it filter by **Alles**, **Vaste prijs** and **Bieden**. From 1100px wide the listings stand beside the price.

On the Price checker page, after the price shows, the scraper reads the bids of up to 25 bid listings from their pages, a few seconds apart, and the page fills them in as they come: the highest bid and when, tagged **Vers bod** when it is at most three days old. Tapping a bid listing opens its bids. Only the amount and date of each bid are kept, not who bid; they are stored with the listing and reused for six hours. Reading stops early when another price check waits, or when Marktplaats refuses a page; those listings say their bids weren't checked. Without listing-page checks on the scraper, no bids are read.

The three suggested offer ranges are explicit negotiation heuristics: **Lowball** is 60–75% of the median, **Good deal** is 75–90%, and **Fair price** is 90–100%. They are not completed-sale values or acceptance predictions. Generic model matching and seller descriptions can be incomplete, and a single recent-results window is not a market census. Results are kept only while this page stays open.

The [HTTP API](API.md#price-checker) describes the price-check routes.

## Negotiations (admins)

**Onderhandelingen** in the sidebar (on a phone, in the menu) lists what the AI buyer does: **Lopend** and **Afgerond**. Each row shows the listing, its state as a dot and a word (Wacht op verkoper, Wacht op jou, Afgesproken · €250, Gestopt · 180 dagen niets gebeurd) and the last thing that happened. Open one to see the conversation: the seller on the left, what went out for you on the right, bids as price chips, the AI's short reasons (in English) and the state changes between them. What is queued but not sent yet says so, and a trial run (**Proefrit**) sends nothing at all.

A question from the AI shows on top of the **Dashboard** as **Wacht op jou**, and in the conversation, with the same words as in Telegram: what **Ja** does and until when you can answer. Answer with **Ja**, **Nee**, **Zelf antwoorden** or **Pauzeer**. The first answer counts, here or in Telegram; a later one says it was already answered. Past its time a question can't be answered any more and says so; **Pauzeer** pauses only while the question still asks.

**Overnemen** stops the AI and lets you write a message or a bid yourself; until sending to Marktplaats is on, it waits in the queue. While you drive, **⋯** records how it went: a price agreed, pickup planned, ordered, paid, picked up, or that it didn't work out (these two ask once more, since they end it). **Teruggeven aan de AI** hands it back. **Afgerond** shows what you paid next to the usual asking price when the negotiation started.

When the AI agreed a pickup with the seller, an **Ophalen** card stands above the conversation: the day and time, the place (with a Google Maps link) and the seller's name. From the day before it is on the **Dashboard** too. Times are Dutch time. Before the time, **Lukt niet** drops it: the AI asks the seller for another time, or, when you drive, you plan it yourself; from the time on, **Gelukt** finishes the negotiation and **Niet gelukt** pauses it. Both Lukt niet and Niet gelukt ask once more, and the first answer counts, here or in Telegram: after Niet gelukt the card is gone until a new pickup is planned.

## Marktplaats account and message drafts

Admins open **Profiel → Koppelingen → Marktplaats** for account connection and draft history. Enable **Prepare drafts automatically** in a product's Notifications settings to create local messages for new matches, independently of Telegram. Copy a draft and open its listing to send it yourself.

OAuth connection requires API credentials issued by Marktplaats. **Automatic first messages are unavailable:** the published chat API requires an existing conversation. Connecting an account does not enable sending. See [account setup, draft behavior and remaining delivery dependency](MESSAGING.md).

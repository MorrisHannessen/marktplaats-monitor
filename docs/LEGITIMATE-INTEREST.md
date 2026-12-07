# Legitimate-interest assessment: Marktplaats sellers' data

> This is the assessment the author wrote for his own hosted instance, which is shut down. It stays because it explains why the app keeps what it keeps about sellers, and for how long, and the code refers to it. "We" is that instance. If you run the app for other people, you are the one responsible for their and the sellers' data: write your own.

Why we may store and use personal data of people who sell on Marktplaats, who never signed up with us (AVG article 6(1)(f)), and what keeps that fair. The privacy policy (`/privacy#verkopers`) tells sellers the outcome. This is our own assessment, not legal advice: have someone with legal knowledge read it before launch, together with the privacy policy and the terms.

- **Version 5**, 22 November 2026: the privacy policy names the negotiations (#101), for users and for sellers; negotiating is a purpose of its own, and the AI buyer contacts sellers; the pickup address leaves the app's pickup messages in the user's Telegram chat after 7 days too (a seller's own message keeps it until the texts are blanked); not telling sellers they talk to an AI is an accepted risk (open points).
- **Version 4**, 18 November 2026: the pickup the AI buyer plans (#81): the seller's pickup address and name, kept until 7 days after the pickup; the address doesn't go to the AI provider.
- **Version 3**, 17 November 2026: the AI buyer's negotiations (#77): what a seller writes to it, how long that is kept, and `forget-seller` for it.
- **Version 2**, 5 November 2026: saved deals are kept for a year, not forever; price checks; what goes to the AI provider; backups; `forget-seller` checks before it deletes.
- **Version 1**, 4 November 2026
- **Review:** before launch, then once a year, and whenever we store something new about sellers, use it for something new, or give it to someone new.

## What we process

From public listings that match what our users search for:

- **From the search results:** the title, the description, the price and its history, the city and the coordinates Marktplaats gives, the attributes, links to the photos, and the seller's ID, name, whether Marktplaats marks them as verified, and whether they show a company website.
- **From the listing page**, for listings we check more closely: the full description and the page details.
- **From the seller's profile page:** how long they have been active, the number of reviews and the rating, and whether Marktplaats checked their bank account, phone number or ID.
- **A fingerprint (dHash) of some photos**, to see whether the same photo turns up at another seller. We don't keep the photos themselves.
- **What we conclude:** the risk score, the reasons for it, and the AI check of the text.
- **In a negotiation of the AI buyer** ([The AI buyer](BUYER.md)), when a user lets the app buy a listing for them: the messages and bids the seller and the buyer exchange, the seller's ID, and the listing's title, link and asking price. Messages can hold an address or a phone number, the seller's or the user's own. After a deal, the planned pickup: when, the seller's pickup address and the name they gave (#81); addresses and phone numbers in the thread reach the AI provider only as placeholders. For now only the admin's own account has the AI buyer.

The listing and profile documents also keep the raw response Marktplaats sent (`raw`). See "Open points".

Most sellers are private individuals, so all of this is personal data: a name, often a city with coordinates, and texts that can say more. We don't look for special categories of data (AVG article 9), and we don't use any that a seller happens to write in a listing.

## 1. The interest

- **Our users' interest:** not being scammed, and knowing what a fair price is. Online purchase fraud through classified sites is common in the Netherlands, and a buyer sees one listing at a time. They can't easily notice that a photo was copied from another seller, that a new account sells far below market, or that a price is out of line.
- **Our interest:** offering that as a service.
- **The public's interest:** it helps prevent fraud, which is also a recognised legitimate interest (AVG recital 47).

These interests are real, present and lawful. They don't depend on the seller doing anything wrong: most listings we score are fine, and we say so.

## 2. Necessity

Could we reach the same goal with less data?

- **Not storing anything,** and only looking at listings live: that finds a fair price, but not a photo that another seller used earlier, nor a price drop over time. Those need history, so we keep it for a limited time (below).
- **No seller name:** the name is part of what a user sees on Marktplaats anyway, and the dashboard shows it so the user recognises the listing. The scam check needs the seller ID (to tell sellers apart) more than the name. We keep the name because the listing shows it, not to build a profile.
- **No coordinates:** the distance from the user's postcode is one of the main filters. We use the coordinates Marktplaats publishes with the listing. We never look up an address.
- **Photos:** we keep only a 64-bit fingerprint, never the image.
- **Raw responses:** see "Open points". We may not need these, which would make them more than necessary.

We only collect listings that match a product a user tracks, or a price check a user starts. We don't crawl Marktplaats as a whole.

## 3. Balancing

**What sellers can expect.** A seller publishes a listing so that buyers find it, read it and compare it with other listings. Being found through a search tool fits that. Being stored for a while by a party they don't know, and getting a risk score, fits less well. We take this into account with the safeguards below.

**The impact on sellers.**

- The data is already public, and we don't publish it again: only users who track that product see it, in their own dashboard and alerts.
- The risk score is about one listing, not about the person. It has no consequences outside our app: we don't report sellers, block them or share scores, and the scam check never contacts them.
- **Negotiating** is a purpose of its own: a user who tracks a product can let the AI buyer negotiate with the seller of a listing for them (for admins only until #83). The AI buyer then writes to the seller through Marktplaats' own messages, from the user's account, about that listing only, as a buyer would. The seller chooses whether to answer, and what they write is the source of what we keep (AVG article 13: it comes from them). It is kept as under "Retention" below, and the AI provider gets the conversation with phone numbers, e-mail addresses, IBANs and addresses replaced where the app recognises them; names aren't replaced.
- A user might decide not to buy from a seller because of a high score. That's a small effect, comparable to the user reading the same signals themselves, and the listing stays visible with the reasons next to it.
- There is no automated decision with legal or similarly significant effects (AVG article 22).
- The AI check is done by a processor, OpenAI (#32). A data processing agreement with them has to be in place before launch; see "Open points". For each listing it checks, it gets:
  - **the listing:** title, description, price, delivery, city and coordinates, when it was posted, the views, favourites and number of photos, and up to 3 of the photos;
  - **the seller:** their name, whether they are a business, how long they have been active, what Marktplaats verified, their reviews and rating;
  - **for comparison:** our own scam signals, the title and seller name of other listings with the same photo, and up to 15 similar listings of other sellers (title, price, city, delivery and the first 200 characters of the description);
  - **about our user:** only the distance in kilometres between the listing and the user's postcode, not the postcode or anything that identifies them.
- The processor is in the United States, so this is a transfer outside the EU. The privacy policy names the legal basis for it. That basis has to be in place before launch.

**Safeguards.**

- **Retention:** `prune-listings` runs every night. It deletes listings and sellers that no search returned for 90 days, and what Postgres keeps about those listings. Saved deals are kept longer, for a year after a product last found them, because the user's list of deals shows them with their seller. The app saves a deal on its own when a listing scores as a good deal, so this is a limit we set, not a choice a user made. Price checks go after a day, photo fingerprints after 180 days, and the record of each search after 30 days. A negotiation is kept while it is open; its message texts, questions and answers are blanked 90 days after it ended, and the rest goes a year after it ended, like saved deals. One with nothing new for 30 days is stopped, so a forgotten one doesn't keep its texts; after money moved (a pickup planned, an order, a payment), it is stopped after 180 days instead. A planned pickup's address and the seller's name are blanked 7 days after the pickup time, whatever the state, also in a question that held it. The copies in the user's own Telegram chat follow: when the message texts are blanked, 90 days after the negotiation ended, the app edits its Telegram messages to a neutral text, and 7 days after a pickup's time (also one moved or cancelled since), it does the same with the messages about that pickup and redraws the status message without the place. A seller's own message that names the address follows the texts. The periods are in `internal/store/negotiation_retention.go`.
- **Objection** (AVG article 21): a seller mails us a link to their profile or to one of their listings. We check that it is really them, then `forget-seller` deletes everything about them, saved deals, price checks and negotiations included (a negotiation without their seller ID, on a listing we no longer have, goes with its year), and puts their seller ID on a skip list. From then on, scrapers drop their listings before logging or storing anything, and a check that was already running doesn't write their data back. We reply within a month. See [Operations](OPERATIONS.md#sellers-data).
- **Backups** hold what was deleted until the backup itself expires. After a restore, we run `forget-seller` again for every objection since that backup, from the list of seller IDs and dates we keep.
- **Access:** only the users who track a matching product see a listing. The databases are reachable only from the server, each part of the app has only the privileges it needs, and the app's own login can't delete from MongoDB.
- **Our terms** forbid users to take sellers' data out of the service to store, publish or sell it, or to harass sellers.
- **Transparency:** the privacy policy has a section for sellers, in plain Dutch, negotiations included (#101).

**Informing sellers** (AVG article 14). We don't contact sellers individually to tell them. We would have to message every seller of every listing we store, through Marktplaats, which we can't do without sending messages they didn't ask for. That would be more intrusive than the processing itself. Article 14(5)(b) allows this, provided we take appropriate measures, including making the information public. The privacy policy is that public information. The safeguards above are the other measures.

## Conclusion

The processing is limited to what the purpose needs, and the data is already public. Sellers can object easily, and the result has no effects outside the app. Our users' interest, and the public's, in recognising fraud is not overridden by the sellers' interests. This holds as long as the safeguards above hold. If one of them stops working, for example if `prune-listings` stops running, the balance changes and this assessment has to be done again.

## Open points

- **Raw responses.** Listings and profiles keep `raw`, the full response from Marktplaats. That may hold more than the fields above. Check what it holds, and drop it, or the fields we don't use, unless a feature needs it.
- **The AI provider's transfer basis and data processing agreement.** Both need to be in place before launch (Legal & privacy P1 "Data processing agreements" in #14). Until then, the AI check is the weakest part of this assessment.
- **Backup retention.** How long backups are kept is up to whoever runs the server, not this repository. Write it down, keep it short (for example 30 days), and say it in the privacy policy.
- **Accepted risk: sellers aren't told they talk to an AI.** The user chose no AI line in the messages for now (#101, Q19 C), and the AI buyer says it is one only when a seller asks directly. A seller's messages come from the seller, so AVG article 13 applies, which has no exemption like article 14(5)(b) for informing them; the privacy policy's section for sellers is the only notice. The AI Act's article 50(1) (telling people they talk to an AI) may apply too. Accepted while only the owner uses the AI buyer; revisit it before anyone else does (#83). Also in #14.
- **The 1-year limit for saved deals** is a judgement call. If a user can unsave a deal one day, or saved deals only matter for a few months, shorten it.
- **Accepted risk: Marktplaats' terms.** This assessment is about the AVG, not about Marktplaats' terms or the database right. See #14, "Accepted risk: Marktplaats' terms".

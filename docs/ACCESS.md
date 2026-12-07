# Marktplaats access notes

Checked on 31 August 2026 during development of the earlier Python collector and this Go migration.

- The official [search API](https://api.marktplaats.nl/docs/v2/search-advertisements.html) exists at `api.marktplaats.nl/v2/search`. A request without credentials returned HTTP 401 from this PC. [Authentication documentation](https://api.marktplaats.nl/docs/v2/authentication.html) describes OAuth client credentials issued by Marktplaats. Current registration eligibility for personal projects was not verified.
- The website JSON endpoint `https://www.marktplaats.nl/lrp/api/search` returned live listings without login/cookies using an honest identifying User-Agent. It is an internal endpoint, not a supported public API contract.
- Marktplaats' [robots.txt](https://www.marktplaats.nl/robots.txt) disallows `/lrp/api/search*`. Its [terms, section 7](https://www.marktplaats.nl/i/help/over-marktplaats/voorwaarden-en-privacybeleid/algemene-gebruiksvoorwaarden.dot.html) restrict systematic retrieval and reuse, with limited exceptions. These tests do not establish that this application has permission for unattended collection.
- No published permissible polling rate was verified. Neither the 300-second default nor the 60-second minimum input value is a rate-limit claim. No stress test was run.
- The native mobile app is not controlled or reverse-engineered. No app secrets, private account information or authentication bypass is used.

Earlier observations confirmed `query`, `limit`, `offset`, date sorting, listing price types and category IDs. A child category alone was ignored. Sending both `l1CategoryId=356` and `l2CategoryId=2954` returned PS5 console-category results. Other named filter encodings follow observed website conventions; `extra_params` is a configurable escape hatch for additional query fields, not a guarantee that the upstream service accepts every possible key. Category-specific filters can differ, and all behavior can change.

The Go service defaults to a paused collector while serving the local settings UI. Get suitable access and choose search/notification settings before enabling its loop. Server access denials and unexpected responses persist a stop state; restarting the container does not quietly resume blocked access.

Telegram uses the official [Bot API](https://core.telegram.org/bots/api). Bots require the recipient to start the conversation, and the [bot FAQ](https://core.telegram.org/bots/faq) recommends spacing messages to a single chat. Phone delivery cannot be verified before configuring a real bot token and linking a chat.


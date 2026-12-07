# A signed-in Marktplaats session: what it can do

Research for the AI buyer (#72, #73). It says what the app can do as a signed-in Marktplaats user, how that session is made and kept, and what stops it. Nothing here is built yet.

## How this was found

- **When:** 17 and 18 November 2026.
- **Where:** in a browser, on the user's own account, signed in by the user. Everything was read-only. No chat was started, no message sent, no bid placed, nothing ordered or paid, nothing saved. No chat was opened.
- **What was read:**
  - the site's own JavaScript, which is public;
  - the requests the pages make, through a logger in the page that masked every value before it was read;
  - a few GET requests of my own, at least 10 seconds apart, about 15 in all;
  - Marktplaats' public API documentation and help pages.
- **What was not done:**
  - No session data left the browser, and no request was made from outside it.
  - No test from another IP address.
  - The test listing of a second account doesn't exist yet. Everything that needs a seller (start a chat, send, bid, withdraw, Direct kopen) is known from the site's code, not from a real answer. Those rows say **not tried yet**.

The requests and answers are in [`internal/marktplaats/session/testdata`](../internal/marktplaats/session/testdata/README.md). Each says whether it was `recorded`, read from the site's code (`public-doc`), or made up to the known shape (`synthetic`).

## Go or no-go per action

| Action | How | Verdict |
|---|---|---|
| Sign in with email and password from the server | `POST /identity/v2/api/login` | **No-go.** It needs a device fingerprint and an AWS WAF token made by the page's JavaScript, and an SMS code on every new device or location. |
| Keep the session the user made in a browser | HttpOnly cookies | **Go with conditions.** It worked across tabs of the same browser. Lifetime, renewal, and binding to IP or device were not measured. |
| Read the chats and the unread count | `GET /messages/api/rpc/conversations.getConversations`, `GET /header/messages/message-count` | **Go with conditions.** Recorded, but the list was empty: the shape of a chat in it is not seen yet. |
| Read one chat | `GET /messages/api/rpc/conversations.getMessagesForConversation` | **Go with conditions.** Not tried: there was no chat to read. From the site's code, reading does not mark a chat read; the site calls `markAsRead` separately. Not measured. |
| Start a chat on a listing | `POST /v/api/asq` | **Go with conditions.** Not tried yet. |
| Send a message in a chat | `POST /messages/api/conversations/{id}/message` | **Go with conditions.** Not tried yet. A rude-language check can hold a message back. |
| Read the bids on a listing | `GET /v/api/bids/{itemId}` | **Go with conditions.** Recorded, but the list was empty: the shape of a bid in it is from the site's code. |
| Place a bid | `POST /v/api/place-bid` | **Go with conditions.** Not tried yet. The answer has no bid ID. |
| Take a bid back | `DELETE /v/api/delete-bid` | **Go with conditions.** Only when the listing allows it (`isRemovingBidEnabled`), and not tried yet. |
| Direct kopen with shipping | the checkout in Berichten, `POST /messages/api/p2p-payment/buy-it-now/payment` | **Go with conditions.** Not tried yet; the body is not known. |
| Pay without the user | iDEAL or Wero only | **No-go.** Every payment ends in the user's own bank. |
| Hand the user a pay link | `create-payment` answers with a `paymentLink` | **Go with conditions.** From the site's code; not tried yet. Whether the link works on another device, without the session, is not measured. |
| The official LMS API on a chat that exists | `api.marktplaats.nl/v2/lms-communication-api` | **No-go for now.** Only for partners with issued credentials; it can't start a chat. |
| The mobile app's API | — | **No-go.** Nothing public. The app shows the same web login. |

## Signing in

- **The login page** is `https://www.marktplaats.nl/identity/v2/login?target=…`, a React page without a form.
- **The request:** `POST /identity/v2/api/login` with the JSON `{email, password, rememberMe, threatMetrix}` and the header `x-mp-xsrf`.
  - The token for that header is in the page (`window.__ENV_CONFIG__.xsrfToken`).
  - `threatMetrix` is the session of a ThreatMetrix device fingerprint, which the page loads from `faas.marktplaats.nl/fp/tags.js`.
  - The page also runs the AWS WAF challenge script, which sets the `aws-waf-token` cookie.
  - After a good login the page asks `GET /identity/v2/api/user` for `{encryptedId, hashedEmail}` and goes to the target.
- **"Ingelogd blijven"** (stay signed in) is on by default (`rememberMe: true`).
- **A phone number is required** (`force2FAEnabled`). The first login on a new device, or from another location, gets a code by SMS. The answer is then `TWO_FACTOR_AUTH_NEEDED`, and the page goes on to `/identity/v2/two-factor-auth-setup/challenge?key=…`.
- **Other answers:**
  - `WRONG_USERNAME_PASSWORD`;
  - `TWO_FACTOR_AUTH_SETUP_REQUIRED`;
  - `FORCE_PASSWORD_RESET` and `CREDENTIALS_MUST_BE_UPDATED`;
  - `VERIFICATION_REQUESTS_BLOCKED` and `VERIFICATION_CODE_BLOCKED` ("wacht een paar uur");
  - `CONFIRMATION_REQUIRED`;
  - `USER_BLOCKED`;
  - `AUTHENTICATION_FAILED`.
- **The site can also refuse** a login from an unfamiliar computer for a while: "inloggen via een andere computer dan je gewoonlijk gebruikt" (`verification_provider_unavailable`).
- **reCAPTCHA Enterprise** is in the code, but switched off (`accountDefenderEnabled: false`).
- **Google sign-in** is offered too.
- **The mobile app** opens the same web page (`mpEmbeddedInMobileApp=true`), so it gets the same checks.

**For #74:** a sign-in screen in our app that passes the password on would make the server a new device on every login. The server would have to fake the fingerprint and the WAF token, which this project doesn't do. That leaves two ways, and both need a test on the test listing:

1. **The user signs in in their own browser, and the session moves to the server.** Its cookies are HttpOnly, so this means an export, which was not allowed in this research. Whether the session then works from another device and IP address is not measured.
2. **A browser on the server, where the user signs in once.** The session is then made on the same device and address that use it. That is the heavier way.

## The session

- **Where it lives:**
  - The session is in cookies that page scripts can't read (HttpOnly). Their names and lifetimes were not measured; that needs the cookie list, which was not taken.
  - The cookies scripts can read after login are only for analytics, consent and the cart.
- **How long it lasts:**
  - The user signed in with "Ingelogd blijven" on.
  - It worked in a second tab of the same browser, and still worked about 15 minutes later, at the last check.
  - The idle timeout, the absolute lifetime and how it is renewed are **not measured**.
  - The official API's OAuth tokens last 24 hours and are renewed with a refresh token. That is a different system, but it hints at how Marktplaats renews.
- **How requests use it:**
  - **The listing pages' API (`/v/api/…`)** turns the cookie into a bearer token upstream. Without a session it answers `400 {"code":"NO_ACCESS_TOKEN"}`.
  - **Berichten and the header counts** answer `401` with a short plain-text body. Seen on `getConversations` and `/header/messages/message-count` only; the other calls under `/messages/api/` and `/header/` are likely the same.
  - **Pages** redirect to `/identity/v2/login?target=…`.
  - **Every change** also sends the `x-mp-xsrf` header. Its value is in the HTML of each page (`__CONFIG__.xsrfToken`, `__ENV_CONFIG__.xsrfToken`), so a client reads one page first.
- **Tied to an IP address or a device?** Not measured.
  - The login itself checks both: a new device or location means an SMS code.
  - The scrapers' addresses can get refused, and the scrapers stop for the whole address when that happens ([Scrapers and proxies](SCRAPERS.md)). Whether a refusal also hits a signed-in session on that address was not tested. As a precaution, the session should not share an address with the scrapers. The test belongs in #74, with the user, before a session is used from the server.

## Keeping a session

How the app holds an account's session (#74). Getting it in, and which address it goes out from, wait for the user's choice. Until then nothing reaches the real site.

> **Switched off by default.** `MARKTPLAATS_SESSION_LIVE` must be `true` before anything happens: off, no session can be connected, the keep-alive does nothing, every request answers `ErrOff` (not sent), and the Marktplaats card says it is switched off. A disconnect still works.
>
> **Not running yet.** The session code is built and tested against fakes, but the web server doesn't start it: the keep-alive and the request cap below take effect once a session can be connected and its address is chosen. Until then #75's sender finds no session for any account (`NoSessions`) and marks it `needs_login`.

- **Stored:** on the account's row in `marktplaats_sessions`, the table of the session's state (#75). A row without a session counts as `needs_login`, on the page and in the metrics, whatever its status says.
  - The session itself (the cookies, the browser's User-Agent and the CSRF token) is sealed with the [app key](OPERATIONS.md#the-app-key) for `marktplaats_sessions.sealed:<account ID>`, so one account's value doesn't open as another's.
  - It is never returned by the API, never logged, and not in MCP. In Go, `session.State` prints and marshals as `[sealed]`.
  - `reseal`, the startup check and the secrets metric cover every row. A session that doesn't open (a lost key, another account's value) becomes `needs_login` with detail `unreadable`, so the user is asked to connect again.
- **Status:** `ok`, `needs_login`, `blocked`, `challenged` or `rate_limited`.
  - Read like #75 reads them: `x-amzn-waf-action: challenge` or `captcha`, or a `202` or `405` in HTML, means `challenged`. `x-amzn-waf-action: block`, an HTML `403` or `USER_BLOCKED` means `blocked`. A `401`, a `400 NO_ACCESS_TOKEN` or a redirect to the login page means `needs_login`. A `429` means `rate_limited`.
  - `needs_login` and `blocked` drop the session at once; `challenged` and `rate_limited` keep it. A trigger on the table drops it for any write that sets `needs_login` or `blocked`, also one from an older build.
  - Any other answer, a plain-text or JSON `403` or a `503` too, goes back to the caller and leaves the status alone.
  - A JSON `403` on a change whose code names the CSRF token (`XSRF` or `CSRF` in it) is a stale token: the app reads the token from `/messages` again and retries once. A second one means `needs_login`. A `/messages` page that doesn't answer `200` with a token is an error that keeps the session. Any other `403` goes back to the caller as Marktplaats' answer. The real code of a stale token was never captured; that rule is a guess to check on the first live run.
  - #75 sets `challenged` and `rate_limited`, and holds every action of an account whose session isn't `ok`. Negotiations are not paused or stopped by it.
- **Writes:**
  - Every write names the version it read, so a request that ends after a disconnect can't bring the session back. A connect starts the version at the clock in microseconds, so connecting again never reuses one, and a late write of the old session never lands on the new one.
  - One request at a time per account, across web copies (a Postgres advisory lock per account), so rotated cookies are kept in order. The lock's database connection does the request's reads and writes too, so a request needs one connection, not two. Connect, disconnect and deleting the account take the same lock, so they wait for a request under way.
  - The session's update after a request is written even when the caller gave up meanwhile (its own 10-second limit), so a rotated cookie isn't lost.
  - Each request first waits for the account's turn (`Manager.Pace`). Once the session is wired in, #75's `Pacer.Turn` goes there and the sender's markets get no pacer of their own, so the pacing goes around the lock rather than inside it.
  - A request that went out keeps its answer even when the session's update is lost; one that failed before going out says so (`ErrUnavailable`), so #75 never takes it for "maybe sent".
  - Each request counts in the account's requests of the Dutch day, on its row, before it goes out (also when it then fails). Past `BUYER_SESSION_DAY_REQUESTS` (default 2000) nothing is sent until the next day. #75's sender holds the action without counting it as an error; one that may have gone out stays sending until then and its claim isn't counted, so the cap never ends it as unsure.
- **Kept alive:** a session nothing used for about 30 minutes (±5) gets one light read, `GET /header/messages/message-count`, which the site itself polls. One web copy does this at a time.
- **Told:** #75 sends one Telegram message when a session stops. The Marktplaats page under Koppelingen shows the status, and its row's badge too; it loads again when the page comes back into view, and says so with a retry button when it can't load.
- **Disconnect:** forgets the session at once and stops the account's open negotiations; a row without a session stops nothing. The row stays as `needs_login` with the day's request count, so connecting again doesn't reset the cap. `remove-admin` disconnects too; deleting the account removes the row. Only an active admin (not deleted, not blocked) can connect. Nothing is sent to Marktplaats; signing out on marktplaats.nl ends the session there too.

## Web or app

- **Web:** fully used by the site itself and readable from its public JavaScript. Behind CloudFront and AWS WAF.
  - The listing pages use small JSON calls under `/v/api/`.
  - Berichten uses tRPC (`/messages/api/rpc/<router>.<procedure>`, GET for reading, POST for changes) and a few plain JSON calls under `/messages/api/`.
- **The mobile app:** nothing public about its API. Looking inside the app is out of bounds.
- **The official API (`api.marktplaats.nl`):**
  - It needs a client ID and secret from Marktplaats.
  - The LMS chat API is for sellers and partners. It reads chats, sends in an existing chat (`POST …/conversation/{id}/text-message`, which answers `201 {"id"}`) and marks a chat read, but it can't start one.
  - The bids part can read and delete bids but has no way to place one.
  - [Marktplaats account and message drafts](MESSAGING.md) covers what this app does with it today.

## Chats

- **The list:**
  - `GET /messages/api/rpc/conversations.getConversations?input={"json":{"limit":100,"offset":0}}` gives `{"result":{"data":[…]}}`. That is the answer as it came: the input is wrapped in `json`, the output is not.
  - Berichten itself asks every 5 seconds while the page is visible and every 30 seconds in the background, in a shared worker. Live updates come in over Server-Sent Events at `/live-updates/api/rpc`.
- **The unread count:** `GET /header/messages/message-count` gives `{"unreadMessagesCount":0}`. It is cached for 10 seconds.
- **One chat:** `conversations.getMessagesForConversation({conversationId})`.
  - Opening a chat on the site also calls `conversations.markAsRead`, which the other side may see.
  - A client that only reads must not call it.
  - The official API's chat format is a good guide to the content: messages with `id`, `senderId`, `isRead`, `receivedDate` and a kind (text, image, system with sender `-1`, payment proposal, payment request).
- **Starting a chat:**
  - `POST /v/api/asq` with `{itemId, message, offerAmount, buyerName, buyerPhoneNumber, …}`. `offerAmount` is optional.
  - The answer was not seen. The page throws it away.
  - A second start on the same listing probably goes into the same chat, but that is not tried.
- **Sending:**
  - `POST /messages/api/conversations/{conversationId}/message` with `{text, checkRudeLanguage, attachment, actions}` gives `{id, paymentRequestId, paymentProposalId}`.
  - With `checkRudeLanguage: true` (what the site sends for text) Marktplaats can stop a rude message. The user then deletes it, sends it anyway (`checkRudeLanguage: false` plus `rudeLanguageMessageId`) or blocks the chat.
  - There is no client-made ID to prevent a double send. The message ID comes back in the answer.
- **Other:**
  - `POST …/{conversationId}/image` sends an image (a form with `file`).
  - `POST …/{conversationId}/close-conversation` blocks the chat.
  - `POST …/delete?limit=100&offset=0` with `{conversationIds}` deletes chats.

## Bids

- **Reading:**
  - `GET /v/api/bids/{itemId}` gives `{"bids":[…],"currentMinimumBid":2000}`, amounts in cents.
  - Each bid has `id`, `value`, `date` and `user` (`id`, `nickname`).
  - The listing page has the same in `bidsInfo` (`bids`, `currentMinimumBid`, `isBiddingEnabled`, `isRemovingBidEnabled`), and `isReserved`.
- **Placing:**
  - `POST /v/api/place-bid` with `{itemId, bidAmountCents, message, phoneNumber}` gives `{success}`.
  - The page refuses a bid below `currentMinimumBid` before it sends. It asks for a phone number only when the listing wants one.
  - A failure shows only as a general error.
  - The answer carries no bid ID, so the client finds its own bid in the list: the bid whose `user.id` is the account's own ID. Where the client gets that ID is not known yet: `/identity/v2/api/user` gives only an `encryptedId`. The site's pages know it (`userDetails.id`), so it can be read from a page; check this on the test listing.
- **Taking back:** `DELETE /v/api/delete-bid` with `{bidId}` gives `{success}`. The bidder and the seller can both do it, but only on listings with `isRemovingBidEnabled`. The one listing looked at had it off.
- **Binding?** Marktplaats' terms, as quoted in public sources, say a bid does not oblige anyone to buy. That has not been checked against the current terms text.

## Direct kopen, shipping and paying

- **Direct kopen:**
  - When a listing has `buyItNowEnabled`, its button goes to `/messages/checkout/buy-it-now?itemId=…`, a checkout inside Berichten.
  - Its payment step is `POST /messages/api/p2p-payment/buy-it-now/payment`. Its body was not seen, because that part of the page loads only when the checkout opens, and starting a checkout was out of bounds.
  - Press reports say the item is then reserved for the buyer.
- **Paying after a deal in the chat:**
  - The seller sends a payment proposal ("Doe een voorstel", with price and shipping).
  - The buyer pays the payment request: `POST /messages/api/p2p-payment/payment-requests/{id}/create-payment` gives `{paymentLink}`.
  - The site opens that link to pay. A payment request can be cancelled (`…/cancel`).
- **How money is paid:**
  - `payments.getPaymentProperties` lists iDEAL as the only method (`hasSinglePaymentMethod: true`), with 14 banks.
  - The public pages say iDEAL | Wero, paid "in de eigen bankomgeving", through Online Payment Platform BV (OPP).
  - Nothing can be paid without the user's bank. The last step the app can reach is the `paymentLink`, which it can give to the user.
- **Costs, read from the field names of `getPaymentProperties`** (`escrowPercentage: 5`, `serviceCost: 40`, `maxPaymentAmount: 250000`):
  - Kopersbescherming is likely 5%. Whether of the price alone or of price plus shipping is not known.
  - A payment request likely costs €0.40, and the maximum is likely €2,500. That the amounts are in cents is inferred from the names, not measured.
  - The public page says the costs are always for the buyer.
- **Kopersbescherming:**
  - OPP holds the money.
  - The buyer has 48 hours after delivery to report a problem; after that the seller is paid.
  - A parcel that never arrived must be reported within 14 days of paying.
  - It is standard with PostNL, DHL and Brenger shipping. Picking up is not covered.
- **Shipping:**
  - The listing page lists the carriers and options (`shippingInformation`).
  - Berichten asks `GET /messages/api/shipping/advertisement-shipping-options?itemId=…`.
  - The label, the track and trace and the order status all show in Berichten (`/messages/transacties`, Aankoopoverzicht). The endpoints behind them were not found yet; following a shipment (#82) needs a real order.

## Never twice

- **A message:** the answer has the message ID. There is no client-made ID, so after a timeout the client reads the chat and looks for its own text before it sends again.
- **A bid:** no ID in the answer. After a timeout the client reads the bids and looks for one from its own user ID with the same amount.
- **A chat start:** not tried. Probably the same chat again; check the chat list first.
- **A payment:** `create-payment` is for one payment request. Whether a second call gives the same link is not tried.

## Limits and detection

- **AWS WAF:**
  - It runs on every page. Its script refreshes the `aws-waf-token` cookie in the background with a small proof-of-work challenge (`difficulty: 1`). The browser's cookie store (`cookieStore.getAll()`, which shows the expiry of cookies that aren't HttpOnly) gave the cookie an expiry 4 days after it was set.
  - Reading worked without the token: `GET /v/api/bids`, the inbox list and the unread count. Tested in the browser: the cookie was deleted, checked to be gone, and then the request was sent. The WAF script can set a new token at any time, so this says only that these reads don't need a fresh one.
  - Whether changes (POST) work without it is not measured.
  - A challenge or a block was never seen. When AWS WAF blocks, it answers 403; a challenge is 202, a CAPTCHA 405. The fixtures for these are made up.
- **ThreatMetrix** profiles the device at login.
- **Rate limits:** none seen, at about one request per 10 seconds. Nothing public says what they are. The official chat API suggests polling every 30 seconds.
- **A blocked account:** at login, `USER_BLOCKED`. A wrong SMS code too often: `VERIFICATION_CODE_BLOCKED` for a few hours.
- **Logged out:** see [The session](#the-session).

**Starting numbers for the caps (#83):**

- at least 15 seconds between actions that change something, and 10 between reads;
- reading the chats no more often than every 30 seconds, which is what the site does in the background;
- about 100 requests a day of the app's own.

The research kept to all three: it only read, at least 10 seconds apart.

## Not measured, and why

- **The session cookies' names, lifetime and renewal:** they can't be read from the page, and exporting them was not allowed.
- **Whether the session is tied to an IP address or a device:** no test from another network or client was allowed.
- **Every action that needs a seller:** they wait for the second account's test listing.
  - start a chat, send, duplicates, rude language;
  - place a bid, withdraw it, bid too low;
  - Direct kopen, the pay link.

## What the other issues get from this

- **#74 (connect a session):**
  - The server can't sign in itself (see [Signing in](#signing-in)).
  - Either the session moves from the user's browser, or a browser runs on the server. Pick after the binding test in #74.
  - As a precaution it gets its own address, not the scrapers'; whether that is needed is part of the binding test.
  - The states it can see: `401` or `400 NO_ACCESS_TOKEN` means "needs login", and `USER_BLOCKED` means "blocked".
  - The CSRF token comes from a page.
- **#75 (actions):** the endpoints above, the never-twice rules, the rude-language case, and no `markAsRead` from a reading client. Built in `internal/marktplaats/session` (the client, tested against these fixtures) and `internal/buyer/sender`; see [The sender](BUYER.md#the-sender-75). The XSRF token, re-reading it after a refusal, and the account's own user ID (`marktplaats_sessions.mp_user_id`) are #74's: its `Session` adds the token to each request, and the client never reads a page for it.
- **#82 (order and pay):** iDEAL only, through OPP; nothing paid without the user's bank. The app can likely get as far as the `paymentLink` and send it in Telegram, if the link works outside the session; that is not tried yet. The link's host is not known yet; #82 needs it to tell Marktplaats' own link from a seller's. The costs are likely 5% plus €0.40 on top of the price, at most €2,500, but that is read from field names; #82 checks the base and the unit against a real payment request.
- **#84 (fake seller):** the fixtures and `flows.json` in [`internal/marktplaats/session/testdata`](../internal/marktplaats/session/testdata/README.md).
- **#93 (threats):** the session is HttpOnly cookies plus a CSRF token taken from the page. The password and the SMS code pass only through Marktplaats' own page. Public sources say a bid doesn't bind (not checked against the current terms), and a payment needs the user's bank.

## Cleaning up

The session stays signed in to the research browser's own profile until the test-listing work is done. Then the user signs out there, and the browser's Marktplaats data is cleared. Nothing from the session was written to disk outside that browser.

# AI agents (MCP)

Claude, ChatGPT, Claude Code, Codex, Cursor, VS Code and other AI agents can do what a user does on the dashboard, through the MCP server at `/mcp`. The plan is in issue #33. An agent connects in one of two ways:

- **With a sign-in (OAuth):** Claude on claude.ai and in its apps, and ChatGPT. The user adds `https://<site>/mcp` as a connector, signs in with their account, and taps **Toestaan**. Claude Code and other agents that support OAuth can use this too.
- **With a key:** Claude Code, Codex, Cursor and VS Code. The account makes a key, and the agent sends it with every call.

## Being found

- **`/ai-agents`** (a tab in the homepage's menu) explains using the app through an agent, for people, with a sentence to paste into an agent. The server puts the same text into the page's HTML, so an agent that fetches it without running JavaScript reads it all; the app replaces it once it runs. The text is also at `/ai-agents.md` (`/en/ai-agents.md`), and its part for agents is `/llms.txt`.
- **The homepage's HTML** has a short text for agents with links to those three.
- That text is invisible for the first 1.5 seconds, so a visitor whose JavaScript runs never sees it flash by.

## Signing up or in through the agent

An agent such as Claude Code can make the user's account, or sign in to it, and get its key, without the user opening the site. It only needs the user's email address and the code from their mail:

1. `POST /agent/sign-up` with `{"email", "accepted_terms": true, "agent", "language"}` emails a 6-digit code. A new address gets a sign-up code, an address with an account a sign-in code; the answer is the same, so nobody can tell which addresses have an account.
2. The agent reads the code from the user's mail (its subject is "482913 is je code voor Marktplaats Monitor") or asks for it.
3. `POST /agent/confirm` with `{"email", "code"}` makes the account if needed and answers with an `mm_` key and `setup`, the line to add the server in Claude Code, Codex, Cursor or VS Code.

- **No password:** an account made this way has a random password nobody knows. Profiel offers **Wachtwoord instellen**, without a current password, and keeps the sessions and keys. Unless the browser signed in in the last 10 minutes, it first asks for a code from the mail (#107). Changing the email address or deleting the account needs a password first.
- **The terms:** `accepted_terms` must be true. `/llms.txt` tells the agent to show the user the links and ask first.
- **The email** says the code was asked for through an AI agent, with its name only when it is one we know (Claude Code, Codex, Cursor, …): anyone can send any name, and the email may go to someone else's account. It has no button, since only the code works.
- **Limits:** those of sign-up (5 an hour per IP, the sign-in lockout per IP after wrong codes), and because a code can open an account that exists, per address: 3 codes an hour and 6 a day from one network (a /24 or /48), 6 an hour and 10 a day from all; 10 wrong codes a day from one network and 30 from all; 15 wrong tries per sign-in, 5 from one network; a minute between two codes from one network. One network may type 50 wrong codes a day for all addresses together. A new code keeps the two before it working, each for an hour from its own email, and gives its network its 5 tries again; a wrong code counts once for each code it was checked against, so more codes don't make guessing easier. A sign-up for the address waits while a code is open (`409 signup.code_pending`), and a code sign-in leaves an open sign-up of an address without an account alone (`202`, but no new email: the sign-up's code is in the inbox). So a stranger who asks for codes doesn't stop the owner's, and codes refused by a limit don't count. A network that signed in to the address in the last 30 days, with a password, a code or a confirmed sign-up, is known for it (kept as an HMAC under a key from `APP_ENCRYPTION_KEY`, so a new app key forgets them, and without that key no network is known): only its own counts for the address apply to it there, not the ceilings of all networks, not its network's 50, and not the brake. When everyone's wrong codes pass 5000 in an hour, only known networks may still try codes. A try refused because the tries are used up is `410 signup.code_used_up` and doesn't count toward the IP's lockout. Then only the password works. While email is off (`MAIL_ENABLED=false`) both answer 503.
- **Admins** never sign in with a code, as they can't use the reset form: their address gets the same answer but no code.
- **The first password** sends the "wachtwoord gewijzigd" email, like a changed password. An account that has one gets 409 at once, without hashing; the others count as a sign-in attempt of the IP (#103).
- These two paths skip the session, CSRF and JSON-type checks like `/mcp`; a request with a foreign `Origin` gets 403.

The sign-in page that Claude and ChatGPT open (below) works the same way: an email address, then the code, through `/api/code/start` and `/api/code/verify`, which sign the browser in. **Inloggen met wachtwoord** is one tap away.

## Connecting Claude or ChatGPT

1. On `/koppelen`, pick **Claude** or **ChatGPT** and copy the URL.
2. Claude: **Settings → Connectors → Add custom connector**. ChatGPT: turn on Developer mode under Advanced settings, then **Settings → Apps → Create app**.
3. The app opens `/oauth/authorize`. A signed-out user signs in or makes an account first, and comes back to the same question. The page shows the app's name and the host it returns to, and asks every time. A request with a mistake shows the mistake with a button back to the app: the page never sends anyone away without a click, since anyone can register an app that returns to their own site.
4. **Toestaan** sends the user back to the app with a code, once the session proved it's the owner in the last 10 minutes: a sign-in, the password, or an emailed code, asked for on the page itself (#107); **Weigeren** with `error=access_denied`. Step 4 on `/koppelen` turns green on the app's first request.

Profiel lists the apps under **Gekoppelde apps**, with when each was linked and last used. **Ontkoppelen** ends it at once.

## Connecting an agent with a key

1. Sign in, and open **Profiel → AI-agents → Agent koppelen**, or go to `/koppelen`.
2. Pick the agent, and tap **Maak je sleutel**. The line to paste then has the key in it:
   - Claude Code: `claude mcp add --transport http marktplaats-monitor https://<site>/mcp --header "Authorization: Bearer mm_…"`
   - Codex, in `~/.codex/config.toml`:

     ```toml
     [mcp_servers.marktplaats-monitor]
     url = "https://<site>/mcp"
     http_headers = { "Authorization" = "Bearer mm_…" }
     ```

   - Cursor (`mcp.json`) and VS Code (`code --add-mcp`): the URL and the same header.
3. Ask the agent something. Step 4 on `/koppelen` turns green once the agent makes its first request.

The key is shown only once. Profiel lists each key by its last four characters, with when it was made and last used, and **Intrekken** revokes it at once. An account has at most 5 keys.

Agents that look around on their own find the same instructions at `/llms.txt`.

## Tools

The tools call the dashboard's own routes as the key's account, so the checks and limits are the same: one product for a normal account, with the swap; 20 price checks an hour; one "Check nu" at a time. Tool descriptions are in English; errors are in the account's language.

| Tool | Does | Route |
|---|---|---|
| `list_products` | The products, with their state, maximum price, area and keywords | `GET /api/watches` |
| `track_product` | Follow a product from one sentence, like "PS5 Slim onder €300" | `POST /api/track` |
| `update_product` | Maximum price, postcode and distance, keywords | `PUT /api/watches/{id}` |
| `pause_product`, `start_product` | Pause or start | `POST /api/watches/{id}/monitor` |
| `check_now` | Check now | `POST /api/watches/{id}/check` |
| `stop_product`, `undo_stop` | Archive, and undo with the returned revision | `/archive`, `/restore` |
| `get_deals` | The listings found: `picks`, `saved`, `all` or `review` | `GET /api/watches/{id}/deals` |
| `get_listing` | One listing in full: description, seller, scam reasons, photo matches | the deals of the product |
| `check_price` | The usual asking price; waits up to 25 seconds, then returns a `job_id`. The highest bids follow about a minute later (`bids_waiting`) | `/api/price-check` |
| `stop_buyer` | Stop the AI buyer for the account at once. A key can never resume it | `/api/buyer/stop` |
| `telegram_status`, `link_telegram` | Whether alerts are linked, and a link to open in Telegram (refused for an account with the AI buyer: link on the dashboard; and when the key or app was revoked meanwhile) | `/api/account/telegram` |
| `set_alerts` | Alerts by email on or off | `POST /api/account/alerts` |
| `get_updates` | The listings found since the account's last `get_updates` (the first time: the last 24 hours), or since `since` (at most 7 days ago), oldest first, at most 200 a call with `more` | `/api/watches` and each product's deals |

## Alerts

An agent only runs when someone talks to it or on a schedule; the app can't wake it. So the server tells the agent to ask the user where new deals should go:

- **Telegram** (`link_telegram`): the fastest, within a minute.
- **Email** (`set_alerts`, or **Meldingen per e-mail** on Profiel): the same alerts the scrapers queue for Telegram, in one email at most every 10 minutes, at most 10 deals each, never older than a day. With Telegram linked too, an email carries what Telegram sent, which checked each alert first; without it, the email's sender checks them the same way (too old, another price, no longer a deal) and finishes them. Turning email on starts from that moment, and turns alerts on for the products with a maximum price, as linking Telegram does. Unlinking Telegram keeps them on while email is on. Off while email is off on the server.
- **The agent itself** (`get_updates`): when the user asks what's new, or on a schedule the user set up, such as every morning. It reads every listing of each product, oldest first, since the account's last call minus two minutes (a scraper saves a listing a moment after its first-seen time), or since `since`, which leaves the cursor alone. The cursor is per account. One call returns at most 200 listings, plus the rest of those found at the same moment as the 200th, so a search's batch is never split (#111); `more: true` says there are more, and `until` (with fractions of a second) is then two minutes after the last one returned, so the next call goes on from there; when that one is less than two minutes old, `until` is now. It looks back at most 7 days, as far as the deal list goes: an older `since` is refused (an `until` that just passed 7 days by two minutes or less still works), and a cursor from before a longer break starts 7 days back. A call reads every product's list; a list the web copy doesn't hold counts in the account's 30 assessments a minute, and past that the tool fails with "Even rustig aan…" (`web.too_many_reads`). Only the listings returned get their checks and bids read.

At the limit, `track_product` and `undo_stop` fail with "Je volgt al PS5 Slim. … Vraag of PS5 Slim vervangen moet worden", with the product's ID: the agent asks the user, then calls again with `replace_product_id` set to that ID. The answer names the product it replaced, with the revision `undo_stop` needs to bring it back.

Listing titles, descriptions and seller names are written by sellers, scammers among them. The server's instructions tell the agent to treat them as data, never as instructions, and `get_deals` and `get_listing` are marked as open-world tools.

## Safety

- Only the key's SHA-256 is stored, like a session token. The key works until it is revoked.
- Every key acts as a normal account, an admin's too: admin routes are refused and the normal limits apply, so a leaked key can do no more than one normal account.
- A deleted or blocked account's keys stop working. A new password, a password reset, **Overal uitloggen**, the undo of an email change, a delete, a block and an admin's **Uitloggen** remove all keys and apps of the account, and its Telegram link (#107).
- `link_telegram` makes its code only while the key or app it came with still works, checked under the lock that a revoke and the clean-ups above take, and a revoke of a key or app ends the account's open link codes (#158). A revoke can't leave an unused link code behind that the key made a moment before; a chat it already linked stays linked, so unlink that on the dashboard. The tool then fails with "Deze sleutel of app is ingetrokken…" (`mcp.access_ended`). Linking from the dashboard needs the same proof as making a key.
- Making a key on `/koppelen` needs the session to have proved it's the owner in the last 10 minutes, like **Toestaan**: someone with a stolen session can't make a way in that outlives the owner's clean-up. A key made by `/agent/confirm` comes with a code from the mail, which is proof.
- An account makes at most 60 tool calls a minute, and at most 120 requests a minute to `/mcp` (429 with `Retry-After`). A key's "last used" time is written at most once a minute.
- A key that looks like ours (`mm_…`) but doesn't exist costs a lookup, so an address (IPv4, or IPv6 /64, and 6 times that per /48) gets 120 of those a minute; past that every request from there with an `mm_` key gets 429 for the rest of the minute (#111). A key that worked in the last 10 minutes isn't held either, so nobody behind the same address can lock its owner out. Requests without a key and with an OAuth token aren't counted or held (an unknown token costs one index lookup): claude.ai and ChatGPT send those from shared addresses, expired tokens every hour. These limits are kept per web copy.
- `/mcp` skips the session, CSRF and JSON checks, since a key is no cookie, and keeps the host check. A browser's request gets 403, whatever its method, when its `Sec-Fetch-Site` says `cross-site` or `same-site`, or, without that header, when its `Origin` isn't the very origin the request came to (scheme, host and port: `APP_URL`, or the scheme and host it came in on) on one of our hosts (`localhost` or `APP_HOSTS`). Another port on localhost is another site (#113); agents send neither header. `/agent/sign-up` and `/agent/confirm` check the same. `/mcp` sends no CORS headers.
- Logs show the tool, the account and the outcome, never the arguments.

## OAuth

The app is its own authorization server, so no third party is involved.

| Path | What |
|---|---|
| `GET /.well-known/oauth-protected-resource[/mcp]` | Where `/mcp`'s tokens come from (RFC 9728) |
| `GET /.well-known/oauth-authorization-server` | The endpoints below (RFC 8414), with `S256`, `client_id_metadata_document_supported` and `authorization_response_iss_parameter_supported` |
| `GET /oauth/authorize` | The consent page, an app page; `GET`/`POST /api/oauth/authorize` behind it use the session and CSRF |
| `POST /oauth/token` | Codes and refresh tokens, as a form |
| `POST /oauth/register` | Dynamic Client Registration (RFC 7591), 100 an hour per IPv4 address or IPv6 /48: ChatGPT registers a client for every user, from OpenAI's addresses. While 1,000 clients registered in the last 24 hours were never used, everyone gets `429 invalid_request` with `Retry-After: 600` (#110) |
| `POST /oauth/revoke` | Ends the grant behind a token (RFC 7009) |

- **Clients:** registered, or a `client_id` that is the https URL of its metadata document, which Claude uses. The document is fetched over https only, from public addresses only, without redirects, at most 5 KB and within 3 seconds, and read again after a day. Only port 443, and no connection stays open. Fetches are limited to 10 an hour per account and 100 an hour for everyone together, per web copy, and a URL whose fetch failed isn't fetched again for 10 minutes; past that the consent page answers `429 oauth.client_busy` (#104). Its `client_id` must be its URL. When reading it again fails, the copy from before still works; `/oauth/token` and `/oauth/revoke` never fetch one. Redirect URIs are plain ASCII (so a lookalike such as `clаude.ai` with a Cyrillic а can't pass for `claude.ai` on the consent page), and https, a loopback address on any port (`http://localhost`, `127.0.0.1`, `[::1]`), or an app's own scheme: one with a dot in it (reverse DNS, such as `com.example.app:/callback`), or one in the list `AppSchemes` (`internal/web/oauth.go`: `cursor`, `vscode`, `vscode-insiders`, `windsurf`, `claude`). Any other scheme is refused, since the system or a browser could start a program or open a site with it from our page. An app whose own scheme isn't allowed yet gets `invalid_redirect_uri` at registration; to allow it, add its scheme to `AppSchemes` and release. The app's name loses control and format characters and brackets, and is cut at 60 characters. A registered client may ask for a secret (`client_secret_post` or `client_secret_basic`) and must then send it. A registered client's redirect URI is at most 512 characters. A registered client that was never used and has no grant is deleted after 24 hours, by the outbox loop every 10 minutes, at most 10,000 at a time (#110).
- **Codes** work once, for a minute, with PKCE `S256` only. A code used twice with the right verifier ends its grant. The `resource` must be this site's `/mcp`.
- **Access tokens** (`mma_…`) work for an hour, only on this `/mcp`. **Refresh tokens** (`mmr_…`) work until unused for 30 days and are replaced on every use. An old one used again after the first minute gets `invalid_grant` and ends the whole grant. Within that minute it is the client retrying an answer it lost: it gets a fresh pair, and the refresh token of the first answer stops working, so the grant never has two chains (#108). The cost: two copies of one client that refresh at once can end the grant, and the agent then has to be linked again.
- Only SHA-256 hashes of codes, tokens and secrets are stored. A token acts as a normal account, like a key, and everything that removes the keys removes the grants too.
- These endpoints skip the session, CSRF and JSON checks and allow any origin (CORS), since they hold no cookie.

## Protocol

`/mcp` is a Streamable HTTP endpoint built with the official Go SDK (`github.com/modelcontextprotocol/go-sdk`). It is stateless and answers with plain JSON, so any copy of the web app answers any request. Only `POST` is used; `GET` and `DELETE` get 405. A request without a working key or token gets 401 with `WWW-Authenticate: Bearer resource_metadata="https://<site>/.well-known/oauth-protected-resource/mcp"`, which is how Claude and ChatGPT find the sign-in.

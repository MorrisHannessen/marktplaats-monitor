# HTTP API

The dashboard uses the following routes. All write routes require JSON and the current `X-CSRF-Token` header, which every response carries. The token belongs to the session cookie, so it changes at sign-in and sign-out and works on every copy of the web app.

Every route has an access level, and a route without one is refused:

- **Open:** `/healthz`, `/llms.txt`, `/api/session`, `/api/login`, the five `/api/signup` routes, the three `/api/password-reset` routes, the four `/api/email-change` routes and the static app files.
- **Signed in:** everything else, unless listed below. Without a session it returns 401.
- **Admins only:** `/api/telegram`, `/api/ai`, `/api/marktplaats`, `/api/messages` and `/api/resume`, which change what all accounts share, the six `/api/admin/accounts` routes, which act on other accounts, `/api/admin/scrapers`, which shows every account's search texts, and `/api/negotiations` and `/api/approvals`: the AI buyer is admin-only for now. A normal account gets 403.

## Email off

While `MAIL_ENABLED=false` ([Email off](OPERATIONS.md#email-and-password-reset)), `GET /api/session` says `"mail": false`, and:

- `POST /api/signup` makes the account at once and signs it in: see [Session](#session).
- `503` with code `mail.off` from `POST /api/password-reset`, `/api/signup/verify`, `/api/signup/resend`, `/api/signup/link/check` and `/link/confirm`, `/api/account/email` and `/api/account/email/resend`, and `/api/admin/accounts/{id}/reset`. It comes after the access level and the request checks, before the route's own: the body, the lockout, the limits, the password. The admin `reset` checks its `{}` body and the ID's form first.
- Everything else answers as below, and emails nobody: nothing is queued. Links sent before keep working.

## Email budget

When the app's email budget for the hour or the day is used up ([Email budget](OPERATIONS.md#email-and-password-reset), #106), a route that would send an email answers `429` with code `mail.budget` and `Retry-After: 3600`, for every address alike, after the route's own checks (the body, the IP limit, the sign-up ticket) and before it looks the address up: `POST /api/signup` and `/api/signup/resend`, `/api/code/start` and `/agent/sign-up`, `/api/password-reset` (after the same delay as its 202), `/api/contact`, `/api/account/email` and `/api/account/email/resend`, and `/api/admin/accounts/{id}/reset`. The open routes may use 75% of the budget, the signed-in email change and the admin's reset all of it. It comes after `mail.off`; while email is off nothing is counted.

## Password reset

Open routes for "Vergeten?" on the log-in page (#16); see [Email and password reset](OPERATIONS.md#email-and-password-reset).

- `POST /api/password-reset` `{"email": "…"}`: always `202 {"status": "sent"}` (unless email is off, [above](#email-off)), after the same delay, whether an account exists or not. Only a normal account that isn't blocked gets an email, at most 3 an hour, the links sent from the Gebruikers page included. `400` for something that isn't an email address; `429` after 10 requests an hour from one IP.
- `POST /api/password-reset/check` `{"token": "…"}`: whom a link is for, without using it: `200 {"email": "…"}`, or `410` with code `account.reset_link_invalid` for a link that is expired, used, replaced, or from the form or the Gebruikers page for an account that is an admin or blocked now.
- `POST /api/password-reset/confirm` `{"token": "…", "password": "…"}`: stores the new password, ends every session of the account and clears this browser's cookie: `200 {"email": "…"}`, `400` for a password outside 10 to 200 characters, or `410` as above.

A link that doesn't work counts as a failed sign-in, so wrong links lock the IP out like wrong passwords (`429`).

## Account page

The signed-in account's own settings (#17). An action that asks for the password checks it like sign-in: it counts in the IP's sign-in attempts first, a wrong one answers `403` with code `account.wrong_password` after a second, and the sixth wrong one in a row `429`. It's 403 rather than 401 because the app treats a 401 as an ended session. Each action checks again, holding the account's row, that its session still works: one that a reset, a delete or "sign out everywhere" in another browser, or an admin on the Gebruikers page, ended meanwhile answers `401`.

- `GET /api/account`: `{email, role, created_at, other_sessions, pending_email: {email, expires_at} | null}`. `other_sessions` counts the account's other sessions that still work. An account has at most 20 (sign-ins at the very same moment can leave one or two more, until the next): a new sign-in ends the one signed in longest ago, and a sign-in ends the session the browser had before (#113).
- `POST /api/account/password` `{current, password}`: every session of the account ends and this browser gets a new one, in the same transaction; reset links go, and so does an address waiting for its link; the account gets "Je wachtwoord is gewijzigd". `200 {other_sessions: 0}`, or `400 account.password_rule` for a password outside 10 to 200 characters or equal to the current one.
- `POST /api/account/sessions/end-others`: the same new session, without a password, which keeps the old session's proof below (signing out elsewhere proves nothing). An address waiting for its link goes too. `200 {other_sessions: 0}`.
- A new password, a reset, end-others, an undone email change, an admin's sign-out, a block and a delete also end the account's AI keys, the apps it let in with OAuth, its Telegram link and its Telegram link codes (#107). A chat that didn't block the bot is told, after the commit, best effort; after a block or a delete it isn't.
- `POST /api/account/email` `{email, password}`: a link to the new address, valid 24 hours; only the newest works. `202 {pending_email}`, also when another account has that address. `400` for an invalid or the same address, `429 account.email_change_limit` after 3 an hour, `503 account.email_change_unavailable` while `APP_URL` is unset, `503 mail.off` while email is off.
- `POST /api/account/email/resend` (`202`, `404` when nothing waits, `429`, `503`) and `/api/account/email/cancel` (`200`) act on the address that waits.
- **Proof it's you (#107).** Making an AI key, `POST /api/oauth/authorize` with `allow`, a Telegram link code from the browser (#158) and the first password need the session to have proved it's the owner in the last 10 minutes: a sign-in or sign-up (every new session counts), the password, or an emailed code. Otherwise they answer `403 account.reauth_needed`. Each checks this holding the account's row, so it can't race a clean-up.
  - `GET /api/account/reauth`: `{fresh_until: time | null, password: bool, email, mail: bool}`. `password` false: the account proves it with a code, which needs `mail`.
  - `POST /api/account/reauth` `{password}` or `{code}`: `200` with the same fields. The password is checked like the others above. A code: `400 signup.code_wrong` with `tries_left`, `410 signup.code_used_up` after 5 wrong ones, `410 account.reauth_code_gone` when none waits, it expired or it was used; wrong codes count as failed sign-ins of the IP too, and a locked-out IP gets `429` before any code is checked. `400 account.reauth_choose` with neither.
  - `POST /api/account/reauth/code` `{}`: emails a code for this session that works 10 minutes, replacing its last one. `204`, `429` with `Retry-After` within a minute of the last or after 3 an hour, `503 mail.off` while email is off. These codes belong to the session, with their own limits, apart from the code sign-in's: another session can't use up, replace or guess away this one's, or lock the owner's sign-in out.
- `POST /api/account/delete` `{password}`: a soft delete. The account's products are archived, its open price checks fail, every session, reset link, change link, AI key and app ends, and so do the Telegram link and codes, and the cookie is cleared. Undo links keep working. `200 {email}`, or `403 account.admin_on_server` for an admin, who runs `remove-admin` first.
- Open, for the links in the emails. A link that doesn't work counts as a failed sign-in, like a reset link.
  - `POST /api/email-change/check` and `/confirm` `{token}`: the link to the new address. `/check` answers `200 {from, to, created_at}`, `/confirm` `200 {email}`. Both answer `410 account.email_link_invalid` for a used, replaced or expired link, or one of a deleted account, and `/confirm` `409 account.email_taken` when another account has the address, or another account's undo link holds it.
  - `POST /api/email-change/undo/check` and `/undo` `{token}`: the link to the old address, valid 7 days, also for a deleted account. `/undo/check` answers `200 {from, to, created_at}`: `to` is the address it puts back. `/undo` puts it back, makes the password stop working, ends every session, change link and reset link, and the undo links of later changes (older ones keep working), and answers `200 {email, reset_token}`, the token missing for an admin. `410 account.undo_link_invalid`, or `409 account.email_taken` when another account has the address.
  - While an undo link works, its address is held: confirming a sign-up with it answers `409 account.exists`.
- `POST /api/login` with the right password for a deleted account answers `409` with code `account.deleted`, `deleted_at` and `restorable`, and no session. `restorable` is false once the account was deleted 30 days ago or longer (#113); a restore then answers `409 account.restore_expired`. With `"restore": true` within those 30 days it restores the account, brings its products back stopped as far as the limits allow, and answers like a sign-in, plus `restored: {products, kept_archived}`. A deleted account that is blocked too gets the `403 account.blocked` below instead, and no restore.

## Gebruikers (admins)

The admin page with every account; see [the Gebruikers page](OPERATIONS.md#the-gebruikers-page-users). None of these routes changes a role, and none acts on the admin's own account.

- `GET /api/admin/accounts`: `200 {accounts, pending_signups}`, both newest first. An account is `{id, email, role, language, you, created_ms, last_sign_in_ms, products, active_products, sessions, blocked_ms, deleted_ms, pending_email}`, with times in Unix milliseconds and `null` for never: `you` is the admin who asks, `products` leaves archived ones out and `active_products` counts those of them that are switched on, `sessions` counts the sessions that still work, and `pending_email` is an address waiting for its link. `last_sign_in_ms` is the last sign-in with the password, or the confirmed sign-up; it is `null` for an account that hasn't signed in since migration 00012. A pending sign-up is `{email, started_ms, expires_ms}`, for the ones whose code still works and whose address has no account.
- `POST /api/admin/accounts/{id}/sign-out`, `/reset`, `/block` and `/unblock` with `{}`, and `/delete` with `{password}`, the admin's own: `200 {account}`, the account as the list shows it now.
  - `sign-out` ends every session of the account, also of another admin.
  - `reset` queues the email the form sends, in the account's language: `409 admin.reset_recent` once the account got 3 reset emails in the last hour, the form's included, `503 mail.off` while email is off, and `503 admin.reset_unavailable` while `APP_URL` is unset.
  - `block` ends the account's sessions, reset links, address change and Telegram codes, fails its open price checks and cancels its pending alerts. Its watches keep their settings but aren't checked, and send nothing, until `unblock`, which also works for a deleted account. Neither sends an email.
  - `delete` is the account page's delete, its email included. The refusals below come before the password, which is checked like the account page's: `403 account.wrong_password` after a second, `429` while the IP is locked out.
  - Refusals: `404 admin.not_found` for an unknown ID; `403 admin.self` for the admin's own account; `403 admin.target_admin` for an admin, except `sign-out`; `409 admin.target_deleted` for a deleted account, except `unblock`; `409 admin.target_blocked` for `reset` of a blocked account. Holding the rows, each action checks again that the admin still is one (`403 web.admin_only` after `remove-admin`) and that their session still works (`401`).
- `GET /api/admin/scrapers`: the [Scrapers page](SCRAPERS.md#the-scrapers-page): `200 {scrapers, working, products, capacity, per_scraper, check_seconds, interval_seconds, searches_day, searches, more_searches}`; `searches_day` is `-1` when the search log can't be read. A scraper is `{id, state, query, products, next_request_ms, last_seen_ms, reason}`, with `state` one of `searching`, `working`, `waiting`, `standby`, `stopped` and `gone`. A search is `{query, email, price_check, state, scraper, next_ms}`, with `state` one of `now`, `queued`, `due` and `paused`. Times are Unix milliseconds, `0` for none.

## Dealregels (admins)

`GET /api/admin/deal-rules` returns the rules that hold (`rules`, and `version`: the ID of their save, "" for the defaults), the `defaults`, the last 10 saves with who saved them, the accessory kinds and the products to try them on. `POST /api/admin/deal-rules/try` with `{ "product": "<watch id or empty>", "rules": { … } }` tries rules on that product (the one that saw the most listings when empty) against the ones that hold, and sums up the deals a day per product; it reads only stored listings. `PUT /api/admin/deal-rules` with `{ "version": "…", "rules": { … } }` saves them, 409 `rules.conflict` when someone saved in between. Rules leave out what stays the default; invalid ones get 400 with the reason. Admins only, like Gebruikers. See [deal rules](DEALS.md#deal-rules-dealregels).

## Koopregels (admins)

What the AI buyer may do on its own, per product and per account ([settings](SETTINGS.md#koopregels-the-ai-buyers-limits)). Admins only, for their own products; a normal account gets `403 web.admin_only`. Nothing enforces them yet.

- `GET /api/watches/{id}/buy-rules`: `200 {rules, revision, defaults}`. `404 watch.not_found` for another account's product, an archived one, or a bad ID.
- `PUT /api/watches/{id}/buy-rules` with `{ "rules": { … }, "revision": n }`: saves them and answers like GET. Send the full rules: a field left out goes back to its default, not to what was saved. `400` with the reason (`buy.*`), `400 buy.pay_needs_cap` for paying without a yes on an account without a spend cap, `409 buy.conflict` when they were saved in between (checked first), `404` as above, `403 web.admin_only` when the account stopped being an admin while the request ran.
- `GET /api/account/buyer`: `200 {settings, revision, defaults}`; `revision` is `0` before the first save.
- `PUT /api/account/buyer` with `{ "settings": { … }, "revision": n }`: saves them and answers like GET. `400` with the reason, `400 buy.cap_in_use` naming the products when both spend caps are cleared while products pay without a yes, `409 buy.conflict` (checked first), `403` as above.

`revision` is which save you edited; `rules.version` and `settings.version` are the version of the JSON itself (unlike the Dealregels, where `version` is the save). The product settings (`GET/PUT /api/watches/{id}`) and the MCP tools don't show the Koopregels.

## Marktplaats session (admins)

The AI buyer's signed-in Marktplaats session of the account (#74). No answer holds the session itself (its cookies, browser or CSRF token), and none of this is in MCP. Connecting comes later.

- `GET /api/account/marktplaats-session`: `200 {connected, session}`. `session` is `null` without one, else `{status, detail, connected_at, status_at, used_at}`. `status` is `ok`, `needs_login`, `blocked`, `challenged` or `rate_limited`; `detail` is a short code such as `logged_out`, never Marktplaats' words.
- `DELETE /api/account/marktplaats-session`: forgets the session at once and stops the account's open negotiations. `200 {connected: false, session: null}`, also when there was none.

## Negotiations (admins)

The AI buyer's negotiations ([The AI buyer](BUYER.md)). Admins only for now (#83 adds a switch per account), and each admin sees and changes only their own: another account's negotiation or question answers `404`, like one that doesn't exist. Nothing here sends anything to Marktplaats. Times are Unix milliseconds.

- `GET /api/negotiations?view=open|finished|waiting|pickups&before=<cursor>`: `200 {items, next}`, 50 at a time, newest first; `waiting` is the open ones with a question for the user that can still be answered (the dashboard's Wacht op jou card, #80); `pickups` is the open ones with a planned pickup, also while a question waits, the first pickup first; without dry runs and pickups answered with Niet gelukt (the dashboard's Ophalen card, #144). A negotiation's `pickup` has `failed: true` once the user said Niet gelukt to it; `next` is the cursor of the next page, `""` at the end. A negotiation is `{id, product_id, product, item_id, title, url, asking_cents, usual_cents, price_type, state, resume_state, driver, paused, dry_run, agreed_cents, created_ms, updated_ms, finished_ms, ai_cost_micro_usd, question, last_event}`. `ai_cost_micro_usd` is what the AI buyer spent on it, in millionths of a dollar (#78). `question` is the open question or `null`. `400 buyer.view` for another `view`, `400 buyer.cursor` for a bad cursor.
- `GET /api/negotiations/{id}`: the negotiation with `rules` (the Koopregels it runs with), `events` (in order) and `actions` (what it queued, sent or kept as a dry run). An event is `{seq, id, at_ms, kind, actor, body, amount_cents, state_from, state_to, approval_id, reason, data}`. `body` is what a seller or the user wrote: show it as text. So are a question's `note` and `step` and an event's `reason`: the agent writes them after reading the seller's words. A question is `{id, negotiation_id, kind, spends_money, note, step, seen_seq, created_ms, expires_ms, status, answer, answer_text, answered_ms, answered_via}`; an open question past `expires_ms` says `expired`. An action is `{id, kind, text, amount_cents, made_by, status, created_ms, finished_ms, error, approval_id, external_id}`: `approval_id` is the question whose answer queued it (a yes, or the user's own words), empty for what the AI queued on its own; `external_id` is Marktplaats' ID once sent.
- `409 buyer.stopped` from a start, `/resume` and an answer while the buyer is stopped for the account, its product or everyone (#83).
- `POST /api/negotiations/{id}/pause`, `/resume`, `/take-over`, `/hand-back` and `/cancel` with `{}`: `200` with the negotiation as it is now. Doing what is already so changes nothing. `409 buyer.not_allowed` for a negotiation that ended. `403 buyer.off` from `/resume`, `/take-over`, `/hand-back` and an answer when the account may no longer use the AI buyer (it was blocked or stopped being an admin meanwhile).
- `POST /api/negotiations/{id}/pickup/cant`, `/pickup/done` and `/pickup/failed` with `{"at_ms": …, "place": …}`, the time (and, from the dashboard, the place) of the pickup the user saw (#81): the user can't make the planned pickup (the agent plans a new one with the seller), picked it up (`done`), or it didn't work out (the negotiation pauses). `200` with the negotiation as it is now; `400 buyer.pickup_at` without `at_ms`; `409 buyer.no_pickup` without a planned pickup, when it has moved since, or after Niet gelukt answered it (the first answer counts); `409 buyer.pickup_time` for `cant` from the pickup's time on, or `done`/`failed` before it (#144). The negotiation has `pickup`: `{at_ms, place, seller_name, failed}` or `null`.
- While the user drives (after `/take-over`, #80): `POST /api/negotiations/{id}/messages` `{text, key}` and `/bids` `{amount_cents, key}` queue a message or a bid as the user's (`made_by: "user"`; a dry run keeps it as `dry_run`), and start the idle periods again. Nothing is sent until #75 sends the queue. `key` is a UUID the client makes once per send: a retry with the same key queues it once. `200` with the negotiation. `400 buyer.send_invalid` for an empty message, a bid outside 1 cent to €100,000, or a missing key; `409 buyer.not_yours` while the AI drives, `409 buyer.paused` while paused, `409 buyer.not_allowed` after the end.
- `POST /api/negotiations/{id}/state` `{state, agreed_cents}` records how a negotiation the user drives went on: `agreed`, `pickup_planned`, `ordered`, `paid`, `done` or `lost`. It moves there in one step, with one event, when the diagram leads there (from `found`, `agreed` is fine: a price agreed in person). A way through `agreed` needs `agreed_cents` unless a price was agreed before, and a price on a way that doesn't pass `agreed` is refused; `agreed` again with a price corrects it (an event with reason `price_changed`). `lost` works also while paused; the others need the AI buyer (`403 buyer.off`) and no pause (`409 buyer.paused`). `200` with the negotiation; `400 buyer.state_invalid`, `409 buyer.not_yours`, or `409 buyer.not_allowed` when there is no way there.
- `POST /api/approvals/{id}/pause` with `{}` (Pauzeer on a question, #80): pauses its negotiation only while the question still asks, like the button in Telegram. `200 {paused: true}`, also when it was paused already; `409 buyer.approval_answered`, `buyer.approval_superseded`, `410 buyer.approval_expired` otherwise.
- `POST /api/approvals/{id}/answer` `{answer, text}`: `answer` is `yes`, `no`, `instruct`, `write` or `stop`; `text` is the user's words, for `instruct` and `write` only (`400 buyer.answer_invalid` otherwise). `200` with the question. The first answer counts, from any channel: a later one gets `409 buyer.approval_answered` with `approval`, the first answer. `410 buyer.approval_expired` once its time is up. `409 buyer.approval_superseded` when something changed after it was asked (the seller wrote, a send failed), with `newer`, the question that replaced it, when there is one. `409 buyer.not_allowed` when its step no longer fits the negotiation. `409 buyer.approval_cancelled` when it was closed by pausing, taking over or ending the negotiation.


## The AI buyer's switches

#83; see [the buyer](BUYER.md#switches-caps-and-the-log-83). A stop works with a key (MCP) for any account; what lets the buyer go on works only from a browser session (`403 buyer.browser_only` with a key).

- `GET /api/buyer` (admins): `200 {allowed, enabled, stopped, stopped_via, stopped_for_all, on, caps}`. `caps` is `{messages, messages_cap, bids, bids_cap, open, open_cap, spent_day_cents, spend_cap_day_cents, spent_week_cents, spend_cap_week_cents}`: what the account used in the last 24 hours and 7 days, and the caps (`null`: no cap).
- `POST /api/buyer/stop` with `{}` (every account, also with a key): `200 {paused}`. Stopping again changes nothing.
- `POST /api/buyer/resume` with `{}` (admins, browser): `200 {resumed}`: the account's stop is lifted, but while an admin has the buyer off nothing goes on (`resumed` 0). `403 buyer.off` for an account without the buyer.
- `POST /api/watches/{id}/buyer/pause` and `/resume` with `{}` (admins; no MCP tool reaches them, and resume works only in the browser): `204`. `404` for someone else's product.
- `GET /api/admin/accounts/{id}/buyer` (admins): the account's status as above. `PUT` with `{"on": true|false}` (browser): `200` with the status; `403 buyer.off` to switch on an account that may not have the buyer, `400 buyer.switch_invalid` without `on`.
- `POST /api/admin/buyer/stop` and `/resume` with `{}` (admins, browser): `204`, the stop for everyone.
## Session

- `GET /api/session` — `{ "required": true, "authenticated": false, "account": null, "mail": true }` plus the CSRF header; safe to call before sign-in. Signed in, `account` is `{ "email": "...", "role": "admin" or "user", "language": "nl" or "en" }`. `mail` is `false` while email is off ([above](#email-off)); every answer with the session view has it, signed in or not.
- Sign-up with a confirmed address (#18). `POST /api/signup` makes no account: it makes a pending sign-up and emails a 6-digit code and a link, both valid for an hour. The account (a normal one, in the request's language) is made, and signed in, only when the code or the link comes back. A taken address gets exactly the same answers, and its owner an email "Je hebt al een account", at most once a day.
  - `POST /api/signup` `{email, password, prompt, mcp}`: `202 {email}` and the `mp_signup` cookie (`Path=/api/signup`, one hour), always after the same second. `400 account.email_invalid` or `account.password_short`, `429 web.signup_limit` (5 an hour per IP), `signup.email_limit` (codes an hour per address, signing up again and the code sign-in's included: 3 from one network, 6 from all) or `code.day_limit` (the day's codes of the address, shared with the code sign-in: 6 from one network, 10 from all); `409 signup.code_pending` while a code sign-in for the address is open, which stays. Signing up again replaces the pending sign-up.
  - `POST /api/signup/verify` `{code}`, with the cookie: `200`, the session view plus `{prompt, mcp}`. `400 signup.code_wrong` with `tries_left`; `429 signup.code_locked` with `Retry-After` (this network's wrong codes of the day, shared with the code sign-in: 10 for the address, or 50 for any address; strangers elsewhere can't close it); `410 signup.code_used_up` (5 wrong), `signup.code_expired`, `signup.done` (confirmed elsewhere) or `signup.gone` (replaced, or no cookie); `409 account.exists` when the address got an account meanwhile.
  - `POST /api/signup/resend` `{}`: a new code and link, the old ones stop. `202 {retry_after: 60}`, `429 signup.resend_wait` with `retry_after`, `signup.email_limit` or `code.day_limit`; `410` as above.
  - `POST /api/signup/link/check` `{token}`: `200 {email, same_browser}`, or `410 signup.link_invalid`. Opening the page uses nothing.
  - `POST /api/signup/link/confirm` `{token, password?}`: the password chosen at sign-up is needed only in another browser than the one with the cookie. Answers like `/verify`, or `403 signup.wrong_password`, `410 signup.link_invalid`.
  - Wrong codes, wrong link tokens and wrong passwords on the link page count as failed sign-ins for the IP's lockout.
  - While email is off, `POST /api/signup` with the same body makes the account at once, without a code, removes a pending sign-up of the address, and signs this browser in: `200`, the session view plus `{prompt, mcp}`, as `/verify` answers, with the session cookie, and the `mp_signup` cookie cleared. A taken address, blocked and deleted accounts included, or one an undo link holds, gets `409 account.exists`, without the padded second; `400` and `429 web.signup_limit` as above. The other four routes answer `503 mail.off`.
- `POST /api/login` — `{ "username": "...", "password": "..." }`, where `username` is the email; sets the session cookie or returns 401 (429 while locked out). The right password of a blocked account gets `403` with code `account.blocked` and no session, and leaves the IP's failed attempts as they were; a wrong one still gets the 401.
- `POST /api/logout` — ends the current session and clears the cookie.
- `PUT /api/account/language` — `{ "language": "nl" or "en" }`; saves the account's language and returns the session (400 for another language).
- `GET /api/account/telegram` — the account's own Telegram link: `{ "state": "none" | "linked" | "blocked", "first_name": "...", "bot": "..." }`. `bot` is empty until an admin has saved a token, and for a chat that isn't linked while the saved token can't be read.
- `POST /api/account/telegram/link` — `{}`; makes a link that works once, for 10 minutes: `201 { "url": "https://t.me/...", "qr": [[true, false, ...], ...], "expires_ms": ... }`. 429 after 5 an hour, 503 without a bot. From the browser it needs proof it's the owner (see the account page): `403 account.reauth_needed` without (#158). Through an AI agent (MCP `link_telegram`) the tool fails with the text of `telegram.link_browser_only` for an account with the AI buyer, and of `mcp.access_ended` when its key or app was revoked or ended while it asked; an agent sees only that text, no status or code.
- `POST /api/account/telegram/unlink` — `{}`; unlinks, turns the account's alerts off and cancels the pending ones.
- `POST /api/account/telegram/test` — `{}`; sends a test message to the account's chat: 202. 409 when not linked or blocked, 429 after 3 an hour.

## Languages

Answers come in Dutch or English: the `Accept-Language` header if it names one of them, which is what the app sends, else the signed-in account's language (MCP and scripts), else the `lang` cookie, else Dutch.

A refused request returns `{ "error": "<text in that language>", "code": "<key>" }`. The `code` stays the same in both languages, such as `track.empty`; an error that isn't meant for a user has none.

## Watches

- `GET /api/watches` — watches, per-watch status, shared connection metadata and request cooldown, and `limit`: how many products the account may follow at a time, `1` for a normal account and `null` for an admin (#15).
- `POST /api/watches` — `{ "config": { ... } }`; create a paused watch and return its ID and revision. With `"replace": { "id": "…", "revision": 4 }`, one of the account's own watches that isn't archived, that watch is archived in the same transaction (a swap); if either step fails, nothing changes.
- `GET /api/watches/{id}` — one watch's configuration and revision.
- `PUT /api/watches/{id}` — `{ "config": { ... }, "revision": 1 }`; update only that watch.
- `GET /api/watches/{id}/status` — per-watch counts, last check and earliest next check. `state` says where the watch is in its cycle; the same status is in every watch of `GET /api/watches`. Read `state`, not the flags beside it:
  - `paused` — off, and no check running.
  - `stopped` — the scrapers are blocked; `blocked_reason` says why. An admin resumes them with `POST /api/resume`.
  - `checking` — a scraper is checking it now. A paused watch is `checking` during a "check now".
  - `queued` — a check is due or was asked for; the next free scraper takes it.
  - `waiting` — on; the next check is at `next_poll_ms`.
- `POST /api/watches/{id}/monitor` — `{ "action": "start", "revision": 1 }` or action `pause`.
- `POST /api/watches/{id}/check` — `{}`; request one check, still respecting shared and per-watch cooldowns.
- `POST /api/watches/{id}/archive` and `/restore` — `{ "revision": 1 }`; archive or restore paused. `/restore` takes `replace` too: undoing a swap.
- `POST /api/track` — `{ "prompt": "PS5 Slim onder €300" }`, and optionally `replace`; track what someone typed, turned on at once: it's checked as soon as a scraper is free, behind the products that were due before it.
- A normal account at its limit, without `replace`, gets `409` from creating, tracking or restoring: `{ "error": …, "code": "watch.account_limit", "limit": 1, "current": { "id": …, "query": …, "revision": … } }`, so the app can offer the swap.

The `config` objects use the fields in the [settings reference](SETTINGS.md).

## Health, Telegram and stop reason

Read routes perform **no Marktplaats requests**:

- `GET /healthz` — service/database health (does not claim the monitor is active).

For admins, shared across watches:

- `POST /api/resume` — `{}`; explicitly clear a source stop reason after resolving it, preserving cooldown.
- `PUT /api/telegram` — `{ "token": "..." }`; asks Telegram which bot it is first. 400 for a token Telegram doesn't know, 502 when Telegram can't be reached; nothing is saved then. A blank token checks the saved one again, and gets a 400 when there is none or it can't be read. A token for another bot removes all links.

## Price checker

`POST /api/price-check` accepts `{ "query": "Mac mini M2 256GB" }` with the existing session and CSRF token and returns 202 with `{ "id": "…", "status": "pending" }`. `GET /api/price-check/{id}` returns the status (`pending`, `running`, `done` or `failed`), and when done the `result`: the check timestamp, fetched/excluded counts, variant groups, supporting listings, common ranges and suggested offers; when failed an `error`. A group has `items` (listings with an amount: `FIXED` or `MIN_BID`) and `unpriced` (`FAST_BID`, "Bieden" without an amount); each listing has `extras` (`{key, text}` tags) and, for a bid listing, `bid_state` (`waiting`, `read` or `unread`), `bids` (`{cents, at_ms}`, highest first, at most 8) and `bid_count`. Bids are read only for a check started with `"bids": true` (the price checker page and the `check_price` tool; adding a product doesn't). While `bids_waiting` is true the scraper is still reading bids: ask again until it is false. A check still waiting five minutes after its price is read as done, its unread listings as `unread`. Invalid queries return 400; a second check while one waits, or a check while every scraper is stopped, returns 409, and more than 20 in an hour 429. A failed search keeps the scraper's backoff or stop, as a watch's search does.

## AI agents

`/mcp` is the MCP server for AI agents; it takes a key instead of a session. See [AI agents (MCP)](MCP.md). The keys, for a signed-in account:

- `GET /api/account/mcp-keys`: `{keys: [{id, hint, created_at, last_used_at}], max}`, newest first. `hint` is the key's last four characters.
- `POST /api/account/mcp-keys` `{}`: `201` with the same fields plus `key`, the only time it is shown. `409 mcp.key_limit` at 5 keys, `403 account.reauth_needed` without proof it's the owner (see the account page).
- `POST /api/account/mcp-keys/{id}/revoke` `{}`: `200 {status: "revoked"}`, or `404 mcp.key_not_found`. It also ends the account's open Telegram link codes, which the key could have made (#158); so does ending an app (Ontkoppelen, a reused token, the app's own revoke).

## Request checks

Writes from another origin, including another subdomain of the same site (Go's `http.CrossOriginProtection`, which reads `Sec-Fetch-Site` and `Origin`), missing CSRF tokens and Host headers other than `localhost` and `APP_HOSTS` are rejected. Static assets use a restrictive content security policy.

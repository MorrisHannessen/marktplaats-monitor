# Marktplaats account and seller-message drafts

The AI buyer replaces these drafts once its agent writes first messages (#78); how is in [The AI buyer](BUYER.md#the-drafts-this-replaces). Until then they work as below.

## Available in this release

**Profiel → Koppelingen → Marktplaats** (admins) provides OAuth connection, reconnect, refresh authorization, disconnect, draft history, copy, listing links, cancellation, pagination and a shared draft-generation pause.

In a product's **Notifications** tab, select **Prepare drafts automatically**, enter a template and save. Available placeholders are `{title}`, `{price}`, and `{city}`. Price is an asking-price label, not an offer. The example preview uses an illustrative price and city. Drafts use the existing alert price and keyword filters, without requiring Telegram. Price-first mode requires a target price. Only new, eligible, fixed-price and unreserved listings qualify. Initial search baselines never create drafts, even if Telegram's first-run option is enabled. Previously seen listings and price drops do not create new drafts. Pausing does not backfill missed listings on resume.

Drafts are created transactionally with listing records and deduplicated globally by listing ID across all watches. They are account-independent local text, not outbound jobs assigned to an account. A cancelled or expired draft retains its deduplication record. Copying does not mark a message as sent: the app cannot observe manual delivery. All saved product edits cancel its existing drafts rather than rewriting message snapshots. Archiving cancels that product's drafts; disconnect cancels all drafts and pauses generation. Draft history remains in Postgres, including message text; treat backups accordingly.

## Automatic delivery is not implemented

Checked 7 September 2026: the official [LMS API specification](https://api.marktplaats.nl/docs/v2/lms/lms-communication-api.yaml) documents `POST /v1/my-conversations/conversation/{conversationId}/text-message`, which requires an existing conversation. It does not document creating buyer-to-seller conversations for arbitrary listings. [Partner onboarding](https://api.marktplaats.nl/docs/v2/lms/index.html) requires arranging access with Marktplaats. The API rejects `messaging.mode: "automatic"`; connecting an account does not enable sending. No seller messages are sent by this release.

To complete automatic first-contact delivery, obtain a supported endpoint, account eligibility, scopes and limits from Marktplaats, then verify it in the sandbox. Implement a separate account-bound delivery queue with account+listing uniqueness, a sending lease, provider idempotency or uncertain-delivery reconciliation, revalidation, account-wide limits and cancellation. Add integration tests before enabling automatic mode.

The AI buyer takes another way (#71, #74): it acts through the account's own signed-in Marktplaats session, which the user connects and the app keeps sealed. The app never asks for or stores the Marktplaats password. See [A signed-in Marktplaats session](BUYER-SESSION.md#keeping-a-session).

## Connect an account with issued API credentials

An ordinary Marktplaats login alone is insufficient: the app requires a client ID and secret issued by Marktplaats. Follow its [OAuth documentation](https://api.marktplaats.nl/docs/v2/authentication.html). Have this exact callback registered (adjust the port if needed): `http://localhost:8080/api/marktplaats/callback`. Marktplaats must confirm local callback eligibility for your client.

Set the following in the project's ignored `.env`, then recreate the container. Do not commit these values:

```dotenv
MARKTPLAATS_CLIENT_ID=your-issued-client-id
MARKTPLAATS_CLIENT_SECRET=your-issued-client-secret
MARKTPLAATS_REDIRECT_URI=http://localhost:8080/api/marktplaats/callback
MARKTPLAATS_SCOPE=your-approved-scopes
```

Then run `docker compose up -d --build` and open the app with the callback's exact host and port. Select **Connect Marktplaats**. Log in and authorize on Marktplaats; the app exchanges the code on its backend and verifies `/v2/me` with one strictly validated same-origin user redirect. Tokens are sealed with the [app key](OPERATIONS.md#the-app-key) before storage and never returned by the local API. Callback state is random, expires after ten minutes, is single-use and is bound to an HttpOnly SameSite cookie. A restart invalidates an unfinished login. Read routes do not contact Marktplaats. Expired credentials expose **Refresh authorization**, which rotates and stores both tokens under a shared connection lock; ambiguous failures require reconnecting. Because there is no delivery worker, refreshing is explicit rather than scheduled.

Disconnect deletes local credentials; it does not revoke Marktplaats-side authorization. Use Marktplaats account settings for provider-side revocation. Losing the app key requires reconnecting, and so does the move from the old `MARKTPLAATS_ENCRYPTION_KEY`, which no longer does anything. Never expose this app to the LAN or internet; the existing localhost/CSRF protections remain in place.

## Verification

The Docker build passed 24 frontend tests, TypeScript checking, the Go test suite and `go vet`. Six new Go tests cover quiet baselines, cross-watch deduplication, disabled-mode backfill prevention, filtering, expiry, global pause, settings/archive cancellation, CSRF, template validation, unsupported automatic mode, encrypted OAuth connection, callback cookie binding/replay, token refresh, disconnect and cross-origin redirect rejection. OAuth uses local mock servers; real Marktplaats credentials and live delivery were not tested. The upgraded localhost container passed its health check. Browser checks verified account setup, the empty history, per-product settings and preview, and the account panel at 390px mobile width. Existing watch settings were not changed during browser checks.

## Local endpoints

- `GET /api/marktplaats/account`: redacted configuration/connection status.
- `POST /api/marktplaats/connect`: starts login and returns an authorization URL.
- `GET /api/marktplaats/callback`: validates the browser-bound OAuth return.
- `POST /api/marktplaats/refresh`: refreshes expired account authorization.
- `POST /api/marktplaats/disconnect`: removes local credentials and cancels drafts.
- `GET /api/messages?watch_id=...&before=...`: up to 50 newest drafts/history records; optional filters/cursor.
- `POST /api/messages/pause`: `{ "paused": true }` pauses generation for all watches.
- `POST /api/messages/{id}/cancel`: cancels an unexpired draft.

All POST routes require the existing CSRF header and JSON body. Existing configuration APIs accept `messaging` with `mode`, `template`, and `max_age_minutes`. Existing saved settings migrate with messaging off.

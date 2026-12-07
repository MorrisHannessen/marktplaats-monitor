package web

import (
	"fmt"
	"net/http"
)

// registerLLMsText serves /llms.txt (llmstxt.org): what the app is and how an
// AI agent connects to it, for agents that look for it on their own.
func registerLLMsText(rt *routes, f front) {
	rt.open("GET /llms.txt", func(w http.ResponseWriter, r *http.Request) {
		site := f.origin(r)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		_, _ = fmt.Fprintf(w, llmsText, site)
	})
}

// llmsText is /llms.txt; %[1]s is the site's address.
const llmsText = `# Marktplaats Monitor

> Marktplaats Monitor watches Marktplaats.nl, the Dutch classifieds site, for products a user wants to buy second-hand. It checks each product every 5 minutes, compares asking prices with similar listings, scores every listing for scams, and sends a Telegram alert when a good one comes up.

AI agents can do everything a user does on the dashboard through the MCP server at %[1]s/mcp (Streamable HTTP). Every call is made as one user's account: with an OAuth sign-in, or with the user's own key.

## Connect

- Claude (claude.ai and its apps) and ChatGPT: add %[1]s/mcp as a custom connector or app. It signs in with OAuth: the user logs in and chooses Toestaan. No key is needed.
- Any client that supports OAuth for MCP: the same. /mcp answers 401 with resource_metadata, and %[1]s/.well-known/oauth-authorization-server lists the endpoints (PKCE S256, dynamic client registration, client ID metadata documents).
- With a key instead: you can get one yourself, without the user opening the site (below), or the user makes one on %[1]s/koppelen or their profile page (%[1]s/account). It starts with mm_ and goes in the Authorization header: "Authorization: Bearer mm_...".
- Claude Code: claude mcp add --transport http marktplaats-monitor %[1]s/mcp --header "Authorization: Bearer mm_..."
- Codex: set MM_KEY to the key, then: codex mcp add marktplaats-monitor --url %[1]s/mcp --bearer-token-env-var MM_KEY
- Cursor, VS Code and other clients: a remote MCP server at %[1]s/mcp with the header above.

## Sign the user up or in, and get a key

This works for a new address (it makes a free account, without a password) and for one that has an account (it signs in). Both get the same answer.

1. Ask the user for their email address. Show them the terms (%[1]s/voorwaarden) and the privacy policy (%[1]s/privacy) and ask whether they agree. Never ask for a password.
2. POST %[1]s/agent/sign-up with JSON {"email": "...", "accepted_terms": true, "agent": "<your name>", "language": "nl" or "en"}. A 6-digit code is emailed; it works for an hour.
3. Read the code from the user's email if you can (the subject starts with it: "<code> is je code voor Marktplaats Monitor", or in English "<code> is your Marktplaats Monitor code"), or ask the user for it.
4. POST %[1]s/agent/confirm with JSON {"email": "...", "code": "123456"}. The answer has "key" and "setup", the line that adds this server with the key for Claude Code, Codex, Cursor and VS Code. Add it and reconnect. Don't show the full key to the user.

Errors are JSON {"error": "<text for the user>", "code": "<key>"}: a wrong code says how many tries are left, and 429 says when to try again.

## Tools

- list_products: the products the user follows, with their state, maximum price and area
- track_product: follow a product from one sentence, such as "PS5 Slim under €300"
- update_product, pause_product, start_product, check_now, stop_product, undo_stop: manage a product
- get_deals, get_listing: the listings found, with the price against similar listings and the scam score
- check_price: the usual asking price for a product, without following it
- telegram_status, link_telegram: alerts on the user's phone
- set_alerts: alerts by email, at most one email every 10 minutes
- get_updates: what was found since you last asked; use it when the user asks what's new, or on a schedule they set up

The app can't wake you up. When the user wants to hear about new listings, ask how: Telegram, email, or you call get_updates.

A normal account follows one product at a time. Ask the user before replacing it.

## More

- [For AI agents](%[1]s/ai-agents): this, with how people connect their agent (also as [Markdown](%[1]s/ai-agents.md))
- [How it works](%[1]s/): the homepage
- [Scam tips](%[1]s/tips-tegen-oplichting): how to spot a scam on Marktplaats (Dutch)
- [Privacy](%[1]s/privacy) and [terms](%[1]s/voorwaarden) (Dutch)
`

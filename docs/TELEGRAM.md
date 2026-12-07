# Telegram alerts

Every account gets its own alerts, through one shared bot. An account links its own chat with one tap; an admin sets up the bot once. Each product keeps its own alert rules (see the [settings reference](SETTINGS.md#notification-settings-which-fetched-products-trigger-telegram)).

## Link your chat

1. On the dashboard, or on a product's **Notifications** tab, select **Connect Telegram**. Unless you signed in or proved it in the last 10 minutes, the sheet first asks **Eerst even: ben jij het?**: type your password (or the code we email an account without one) and select **Ga verder** (#158). A linked chat gets your alerts, and for an account with the AI buyer says yes to what it spends, and it stays linked after you sign out, so someone with a stolen session must not link theirs. A sheet left open past the code's 10 minutes asks again before it makes a new code. Revoking an AI key or app ends an open link too: close the sheet and open it again for a new one.
2. Telegram opens in a new tab. No Telegram on this computer? Scan the QR code with your phone. The link works once, for 10 minutes from when it was made; only the newest one works, and you can make 20 an hour.
3. In Telegram, tap **Start**. The bot replies, and within two seconds the page shows **Connected to Telegram**.
4. Alerts are now on for your products that have a max price. For a product without one, turn on **Send alerts** yourself. Linking doesn't send old listings, only what a check finds from now on.
5. Select **Send a test alert** to see it arrive (3 an hour), and turn on Telegram's notifications for that chat on your phone.

You don't copy a token or a chat ID. The link carries a one-time code, not your email address, and the app never sees your phone number: a chat only gives it the chat's ID and the first name you set in Telegram.

With unsaved changes on a product, save them first: linking and unlinking change the product too.

## What happens when

- **One chat per account, and one account per chat.** A link for another account than the chat's doesn't move the chat: the bot answers whose the chat is and whom the link is for, both masked (j•••@…), and to send `/ontkoppel` first, then tap the link again, which still works until its 10 minutes are up (else make a new one) (#115). The same refusal again within 10 seconds isn't repeated. So one tap on someone else's link can't take your chat over. Linking a new chat to an account that had one moves the account's link, and the old chat is told.
- **Private chats only.** A group gets a short reply and no link.
- **Unlinking**, with the button or by typing `/ontkoppel` or `/unlink` to the bot, turns alerts off on your products and cancels the ones still waiting. `/stop` stops the AI buyer (see below); an account without the buyer is told it is off and how to unlink.
- **Blocking the bot** does the same, and the page says so. A send that Telegram refuses with a 403 counts as a block too.
- **Unblocking the bot** restores the link and turns alerts on again the way linking does.
- **Language:** the bot writes in your account's language. A chat without an account gets the language of its Telegram app: English for `en…`, otherwise Dutch.
- **Anything else you type** gets one short reply at most every 10 seconds. The bot only sends alerts, and the AI buyer's questions and notices.

## The AI buyer in Telegram (admins)

For an account with the [AI buyer](BUYER.md) (admins, until #83 adds a switch per account), the linked chat also gets the buyer's questions and news. Nothing here reaches Marktplaats: an answer only changes the negotiation, and sending is #75.

The linked chat says yes to what the buyer spends, so for such an account Telegram is linked from the dashboard only. An AI agent's key (`link_telegram` in MCP) gets a refusal. For other accounts an agent's link is made only while its key or app still works, checked under the same lock a revoke or a clean-up takes; a revoke of a key or app also ends the account's link codes that are still open (#158). When a new link replaces the account's chat, or an unlink ends it, that chat is told, best effort. A new password, a reset, **Overal uitloggen**, an undone email change and an admin's **Uitloggen** unlink the chat too, and tell it why (#107): someone with a stolen session could have linked their own. A block or a delete unlinks it without a word. `make-admin` unlinks the account's chat, to be linked again on the dashboard ([threat model](BUYER-THREATS.md)).

**Questions.** Each question is a message of its own: the listing, the asking price and your max, what the seller said last, what **Ja** does (taken from the stored step, never from the AI's note) and until when you can answer (with the day when that isn't today). A message always fits in Telegram's 4096 characters: the messages a step proposes share 1500 of them. The buttons:

- **Ja** applies exactly that step. **Nee** sends the AI back to think again. When the step's text is cut short to fit, there is no **Ja**, and a Ja pressed anyway doesn't count: choose **Nee** or **Zelf antwoorden**. A yes to the whole text comes on the dashboard with #80 ([#139](https://github.com/MorrisHannessen/marktplaats-monitor/pull/139)).
- **Zelf antwoorden** asks for your own words. Type them as your next message within 10 minutes, and before the question expires. A reply to the bot's prompt counts only for the latest one: a reply to an older prompt, or to another message, answers nothing, and the bot says so. They go to the AI as an instruction; the AI writes the message itself. While the bot waits, the buttons stay under the question: **Ja** (not on a cut text), **Nee** or **Pauzeer** answer it and end the wait. So does a command such as `/help` (not `/stop`, which pauses everything).
- **Pauzeer** pauses that negotiation, as on the dashboard, while the question still asks. A paused question's message keeps saying so, also after a resume. Pausing always works, also for an account that can't use the buyer any more.

The question is answered through the same store function as on the dashboard, so the first answer counts, wherever it comes from. A short note on top of the chat says what happened. After an answer, or when the question expires, closes or is answered elsewhere, the message is edited: its buttons go, and a line says what counted (**Ja · bieden: €270**, **Verlopen om 14:05**, **Ja · via het dashboard**). A press on an old message changes nothing and says why. If Telegram refuses a closed question's new text, at least its buttons go.

Only the chat linked to the question's account can answer it, in a private chat, by the user of that chat. A press from another chat or account, or for an account that may not use the buyer (any more), is refused with a short note.

**Notices.** Each negotiation has one status message, edited with each step: bids, counter-offers, messages sent, the deal and the end, the last 8 lines. An idle notice (30 days without news) and the end of a negotiation (not a proefrit that ran out) also get a message of their own, so your phone gives a push. A question is always a new message.

**Only what happens from now on.** A chat gets news from the moment it was linked. When you link a chat (a new one, the same one again, or another account's), the bot's earlier buyer messages turn neutral, and the chat gets the questions that are still open and status messages only for what happens after the link: nothing about negotiations that ended before, and a status message lists no event from before it. While a chat blocks the bot, or the account can't use the buyer, the news is taken in without a message, so an unblock doesn't bring a burst of old notices. The release that brings this marks everything that happened before it as seen, for every chat linked then, and for every account, also one that can only use the buyer later.

**Laat de AI bieden (proefrit).** A deal alert gets a **Laat de AI bieden** button when your account may use the buyer and the product's Koopregels are on. Under it is **Bekijk op Marktplaats**, a link in place of the text's own link; a link that isn't a plain `https://…marktplaats.nl` one stays in the text. Other alerts don't change. A press starts a dry run on that listing: the AI decides as usual, and nothing goes to the seller. The AI only decides while the `buyer` service runs ([AI buyer](BUYER.md)); without it the proefrit starts but nothing happens.

- Only the chat linked to the alert's account can press it, in a private chat. A short note says what happened: started, already running, the alert or listing is too old (also for an alert that isn't yours, so it tells nothing), the Koopregels are off, you skip this seller, or the account can't use the buyer.
- The negotiation's status message is headed **Proefrit** and lists what the AI would have sent since the chat was linked: **Niet verstuurd: bod €250**, or the message, shortened.
- Its questions say **Proefrit ·**, and **Ja** only applies the step in the dry run.
- A dry run with no news for 24 hours is stopped (**Proefrit afgelopen**) at the next nightly prune, so it doesn't hold the listing. One that waits on you (a question that still asks, a pause) or on a planned wake is left alone.

**`/stop`** stops the AI buyer for your account (#83): every running negotiation pauses, their questions close, what was queued is cancelled (your own messages too), and no new one starts. The bot says how many it paused. **`/hervat`** or **`/resume`** lets it go on: only what the stop paused, not a negotiation you paused yourself, and not while an admin has it stopped.

**Notices.** The bot tells you when the buyer is stopped or resumed elsewhere (the dashboard, a key), switched on or off, stopped for everyone, paused for a product, hits a cap, or when a product's max or mode or your spend caps change.

**Sending.** The questions and notices go out with the alerts, in the same round, under the same lock and pace, so two web copies never send one twice and Telegram's limits hold for both. One chat gets at most 5 of them per round, and each kind is read a few per chat, so a long backlog doesn't hold up the others. A 403 marks the chat blocked and a 429 makes it wait, as for alerts. A message Telegram refuses on its own (a 400) is tried 3 times and then left, without holding up the chat. Before a message goes out the first time, its row is marked as sending: if the app stops between Telegram and the database, a question or a status message is sent again (a copy too many is better than a question you never see), and a notice is not (the status message says it too). If you delete a question's message and the bot later edits it while the question still asks (when you press **Zelf antwoorden**, for example), it sends the question again; a closed question's message stays deleted. A deleted status message comes back with the next news. The chat is checked again just before each send, so a message never goes to a chat that moved to another account during the wait; a press or an own answer checks it inside its transaction. What a press, an own answer or `/stop` changes is stored with the update's offset in one transaction, so after a crash it never acts twice.

**Gone from the chat.** A message whose negotiation or question was deleted (the seller asked to be forgotten, the retention period ran out), whose account was deleted, or whose texts were cleared, is edited to a neutral **Dit bericht is niet meer actueel.** (with the product's name, unless the account was deleted) and then forgotten. So are the messages left in a chat that is no longer the account's (unlinked, or linked to another account) or that linked again, and their buttons go. If Telegram refuses the new text, the buttons are removed. A wait or an outage is tried again later, never given up. A chat that blocks the bot gets it after the unblock; an unlinked chat that blocks the bot is tried once a day for 30 days.

**After a deploy.** Old web copies don't read button presses. While one still polls, a press can get no answer; press again.

## Set up the bot (admins)

1. In Telegram, create a bot with the official **@BotFather** using `/newbot`. Do not paste its token in chat or commit it to Git.
2. Under **Profiel → Koppelingen → Telegram-bot**, paste the token into **Bot token** and select **Save token**. The app asks Telegram which bot it is first, and saves nothing if Telegram doesn't know the token or can't be reached.
3. Set `APP_URL` in `.env` to the site's address, such as `https://example.com`. The bot's messages link to it; without it, they leave the link out.
4. Link your own chat, as above. Admins link the same way as everyone else.

That page also shows the bot's name, how many chats are linked and how many of those blocked it.

Saving a new token for the **same bot** changes nothing else. A token for **another bot** removes every link, turns those accounts' alerts off and starts reading the new bot's updates from the beginning, so everyone links again. A chat only works with a bot its user started, so the old links couldn't receive anything. The AI buyer's messages and pending own answers of the old bot are forgotten too: the new bot can't edit the old one's messages, so those stay as they are in Telegram.

## Running it

The web app reads the bot's updates with long polling, so it needs no public address and no extra open route. One web copy at a time does this, under a Postgres lock, and it stores how far it got, so another copy carries on where one stopped. Telegram keeps unread updates for 24 hours.

**One bot, one reader.** Telegram answers 409 when two programs read one bot's updates, and a webhook blocks polling altogether; the app logs this and tries again, and never deletes a webhook. So a local copy needs a test bot of its own from BotFather. On the production token it fights production over updates, and both miss messages.

The token comes from **Profiel → Koppelingen → Telegram-bot**, and from nowhere else. `TELEGRAM_BOT_TOKEN` and `TELEGRAM_CHAT_ID` in `.env` do nothing; remove them.

## How the token is kept

The token field is write-only: the API never returns the token, and it stays out of the logs. In Postgres it's sealed with the [app key](OPERATIONS.md#the-app-key), so a copy of the database doesn't show it.

When the server no longer has the key that sealed the token, the app still starts, and the card says **Token unreadable**. Alerts wait in the queue until an admin pastes the token again; one older than the product's maximum alert age (60 minutes by default) is cancelled instead of sent late.

## What Telegram receives

For an alert: the watch's search phrase, the listing's title and price label, its city, the scam check's result and a link to the listing. For a linked account, the bot's reply after linking and the test message also contain the account's email address, and a link for another account than the chat's shows both addresses masked (j•••@…). For the AI buyer: the listing's title, asking price and your max, the seller's last message (at most 300 characters), a message the AI proposes to send, bids and the agreed price, a planned pickup's time, place and the seller's name (with a Google Maps link), and what you type for Zelf antwoorden. When the texts of a negotiation are cleared after 90 days (see [How long it is kept](BUYER.md#how-long-it-is-kept)), or the negotiation is deleted, the bot edits its messages (questions, status messages and notices) to a neutral **Dit bericht is niet meer actueel.**, so the chat no longer shows the seller's words either; Telegram may still keep its own copies. 7 days after a pickup's time, also one moved or cancelled since, the bot does the same with the messages about that pickup, and redraws the status message without the place and the seller's name. Phone delivery depends on Telegram and your device settings.

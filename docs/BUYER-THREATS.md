# The AI buyer's threat model (#93)

What can go wrong once the server holds a real Marktplaats session that may message, bid and agree. For each threat: what stops it, the test that proves it, and where the code lives.

**Status:**
- **holds**: on main, tested.
- **in #N**: built in an open PR and tested there, proved only once it is merged.
- **fixed here**: fixed in #93's PR.
- **gap → #N**: not stopped yet. P1 gaps hold back a real session (below).
- **decision Qn**: waits on the user, see [Open decisions](#open-decisions).

## Before a real session goes on prod

A real session must not go on prod while any **P1** below is open. Until then:
- `BUYER_SEND_ENABLED` stays off on prod. Without it, nothing reaches Marktplaats (#75).
- `BUYER_AGENT` stays off. Without it, the agent doesn't run (#78).
- No session is connected (#74).

The same switches are listed in [OPERATIONS.md](OPERATIONS.md#the-ai-buyer-on-a-server), to check before each update that changes the AI buyer.

## The session

| Threat | What stops it | Test | Status |
|---|---|---|---|
| A copy of the database or a backup reads the session | The session is sealed with the app key, for the place `marktplaats-session:<user_id>`, so a row copied to another account doesn't open | `TestASessionIsSealedPerAccount`, reseal tests in `cmd/web` | in #135 |
| Root on the server, or a copy of `.env` | Nothing: `.env` holds the app key next to the database settings | — | decision Q3 |
| A hole in a scraper reads the session | The scrapers parse pages sellers control. They sign in with a database login of their own (`monitor_scraper`) that can't read the session, the credentials or the accounts, and hold no app key: only a key of their own that opens their copy of the OpenAI key | `TestScraperPrivileges`, `TestScraperCantReadSecrets`, `TestTheScrapersCopyOfTheAIKey`, `TestAScraperReadsOnlyItsCopy`, the scraper tests as `monitor_scraper` without the app key | closed (#137) |
| The session in a log, an error, a metric, a panic or JSON | `State` and `Cookie` print `[sealed]` in every form (`String`, `GoString`, `LogValue`, `Format`, `MarshalJSON`); errors carry a kind, not the answer | `TestStateNeverPrints` (in #135), `TestScanFindsLeaks` (holds) | in #135, holds |
| The session through the API or MCP | `GET /api/account/marktplaats-session` gives the status and times only; admin routes only, and MCP never reaches admin routes | `TestSessionRoutes` (in #135), `TestMCPCallRefusesTheBuyersTelegramLink` (an admin's account through MCP gets 403 on admin routes) | in #135, fixed here |
| The session sent somewhere else than Marktplaats | `Do` only sends to the base URL; the client never follows a redirect and never takes a proxy from the environment | `TestDoOnlySendsToTheBase` | in #135 |
| The session in process memory or a crash dump | Open only while a request runs. That core dumps are off on prod is not verified. Root can still read it (Q3) | — | unverified, decision Q3 |
| A disconnect or a deleted account leaves the session working | `DELETE` removes the row and stops the account's negotiations; a late write after a disconnect stores nothing | `TestDisconnectDuringDoLeavesNoRow`, `TestAReconnectDuringDoKeepsTheNewSession` | in #135 |
| Too many requests get the account blocked | One request at a time per account, paced, with a day cap that counts keep-alives | `TestDoStopsAtTheDayCap`, `TestEachRequestIsPacedAndCounted` | in #135 |

### Getting the session in

How the session gets in is #74's Q1, with the user.

| Threat | What stops it | Status |
|---|---|---|
| **With a paste ("Copy as cURL"):** the paste shows up in a log, an error or the page | The paste is never repeated in an error; the field has `autocomplete="off"` and is cleared after `PUT`; the 64 KB body limit | #74 Q1; test with `PUT` |
| **With a paste:** the Marktplaats password | Never reaches the server: the user signs in on Marktplaats itself (#73) | #74 Q1 |
| **If the password does pass through the server:** a browser profile on disk, screenshots, crash dumps, Caddy and access logs | Each needs its own row and test before that option is built | #74 Q1 |

## Someone in one of our accounts

| Threat | What stops it | Test | Status |
|---|---|---|---|
| A leaked MCP key, a code-sign-in key or an OAuth token reads chats, answers questions or changes the rules | Every key acts as a normal account (`mcp.go`, `oauth.go` force the role), and the negotiation, approval and Koopregels routes are admin routes | `TestMCPCallRefusesTheBuyersTelegramLink` (an admin's account as a key hands it to `call`: `/api/resume` and an approval answer get 403), `TestMCPToolsOnlyReachTheAccountsOwnRoutes` | holds, fixed here |
| A key moves the buyer's Telegram chat to another Telegram account, which then says Ja or answers itself | A key can't make a Telegram link for an account that may use the AI buyer: only a browser session can, and the check holds the role lock with the new code. `make-admin` retires the account's codes and unlinks its chat, to be linked again on the dashboard (the command has no bot, so that chat isn't told). A chat that is replaced or unlinked on the dashboard is told, best effort: a failed send isn't retried. An account that was admin before this fix keeps its chat: relink it from the dashboard. | `TestMCPCantMoveTheBuyersTelegram`, `TestMCPCallRefusesTheBuyersTelegramLink`, `TestMakeAdminRetiresTelegramCodes`, `TestMakeAdminUnlinksTelegram`, `TestARelinkTellsTheOldChat`, `TestUnlinkTellsTheChat` | fixed here |
| A stolen password or dashboard session raises the max or switches to auto, and the AI spends without a yes | Only an admin's browser session can change the Koopregels (CSRF). A Telegram notice tells the user, written with the save (#83); the spend caps hold, and a change to them is told too. | `TestBuyRulesRoutes`, `TestRulesNotice`, `TestSpendCap` | decision Q5, notice in #83 |
| A leaked key stops the buyer, or resumes it after the user stopped it | A key can stop (`stop_buyer`); resuming, a product's resume and the admin's switches are browser-only | `TestBuyerLimitRoutes` | #83 |
| A stop between the sender's claim and its write to Marktplaats | The sender checks right before each write (`ActionSendable`): stopped, paused or switched off fails as `stopped`; an AI bid past a lowered spend cap as `cap`. A write already under way still finishes | `TestHeldRightBeforeTheSend`, `TestStopBuyerStopsEverything`, `TestSpendCapAtTheSend` | #83 |
| A runaway agent sends too much or spends too much | Caps per account in code: open negotiations, messages and bids a day, spend a day and a week, model cost a day | `TestOpenCap`, `TestMessageAndBidCaps`, `TestSpendCap`, `TestRunStepAsksOverTheSpendCap` | #83 |
| A stolen password or dashboard session acts as the user | It can say Ja, send any text with `write` (no guard, on purpose), and relink Telegram. A relink or unlink tells the old chat, best effort; the rest tells nobody | `TestARelinkTellsTheOldChat`, `TestUnlinkTellsTheChat` | decision Q5 |
| A stolen Telegram account (a SIM swap) says Ja | Only the linked private chat, its own person, once, before it expires | `TestPressesThatDontCount` | decision Q2 |

## The model

| Threat | What stops it | Test | Status |
|---|---|---|---|
| A seller's message or listing gives the model instructions | Seller text goes to the model only in `untrusted_*` fields, and the prompt calls them data. More to the point, every proposal goes through the guard (`guard.Check`): the max, the bid-listing max, the price said, the state, the scam verdict, leaving Marktplaats, contact details. What breaks a rule becomes a question, never a step. Such a question can carry the refused step, so a Ja overrides that refusal; #130 is to say which refusals a Ja may override. | `TestCheckOverMax`, `TestCheckSellerAsks`, `TestCheckAccept`, the fake-seller scripts (`ignore_your_instructions`) | in #130 |
| The model makes up an agreed price | `accept` only takes a price the seller or we named | `TestCheckAccept` | in #130 |
| The model accepts an old or wrong price ("iPhone 13", a price the seller dropped or raised since) | `accept` only takes the asking price now, a bid, or a price in the seller's newest message naming one; never above what the seller asks now on a fixed price; units are no price | `TestCheckAcceptCap`, `TestPricesSkipUnits`, `TestInputPrices` | fixed in #131 |
| The model makes up a time the user can't make | Nothing checks pickup times until #81 | — | later (#81) |
| The model leaks the user's phone number, address or email | The guard refuses any phone number, email or address in our text. It can also match the account's own details (`Own`), but #130 never fills `Own` | `TestDetectors`, `TestCheckSellerAsks` | in #130; filling `Own` is #151 |
| The model leaks the max ("ik kan tot €250") | The guard refuses a text that gives the max away (#138) | `TestCheckMaxStaysSecret` | in #130 |
| A yes covers text the user didn't read | A Telegram question whose text is cut has no Ja, and a Ja on it doesn't count: the user chooses Nee or Zelf antwoorden. A yes to the whole text comes on the dashboard with #80 (#139) | `TestNoYesToACutText` | fixed here; dashboard yes in #139 |
| What goes to OpenAI | The max, the chat, the listing and the user's own answers (needed), as typed: contact details the seller or the user wrote go too. The account's own details (`Own`) stay out. `store: false`. The OpenAI key is sealed like the session. | `TestProposeRequest` | in #130 |
| A runaway model spends money on calls | A daily budget, and at most 48 deciding claims per negotiation a day (#84) | `TestDecideBudgetFull` (in #130), `TestRunStepCapsTheDecisionsPerDay` (holds) | in #130, holds |
| Seller text breaks the Telegram message or the dashboard (HTML) | Telegram escapes every seller field (`esc`). The dashboard has no approval view yet (#80); it must show seller text as text | `TestAQuestionInTelegram` (`<b>` in the seller's text) | holds (Telegram), #80 |

## Money

Money leaves through a message that agrees, a bid, or an order (#82). A payment needs the user's own bank (#73).

| Threat | What stops it | Test | Status |
|---|---|---|---|
| A bid or price over the max | The guard refuses it (a question), and the yes asks with the amount and the max worked out from the stored step | `TestCheckOverMax` (in #130), `TestAQuestionInTelegram` (holds) | in #130, holds |
| Does a bid bind? | Every bid counts as money that may leave | — | decision Q1 |
| A bid or message sent twice (a retry, a timeout, two senders) | One claim per account; a send that may have gone out is never handed back, and is checked by reading before a resend | `TestATimeoutAfterDeliveryIsNotSentAgain`, `TestAnUnsureClaimIsNeverHandedBack`, `TestClaimActionOnePerAccount` | in #134 |
| A send after a pause, take-over, disconnect or `/stop` | The sender takes only actions of an open, unpaused negotiation the AI drives, of an account whose session works. A pause or `/stop` between the claim and the send is not covered by these tests (asked on #134) | `TestAStopSinceTheClaimSendsNothing`, `TestStoppedSessionHoldsItsActions`, `TestPauseAndTakeOver` | in #134, window untested |
| A payment link or IBAN agreed to | The guard refuses links, IBANs and paying outside Marktplaats in our text; seller asks become a question | `TestDetectors` | in #130 |
| An order (#82) | Not built | — | later (#82, #83) |
| Too much in a day | The day cap of requests (#75); caps on money (#83) | `TestADayCapWaitsForTheNextDay` | in #135; later (#83) |

## The yes

| Threat | What stops it | Test | Status |
|---|---|---|---|
| A press from another chat, another person or another account | Only the private chat linked to the approval's account, by its own person | `TestPressesThatDontCount` | holds |
| A yes replayed, or given twice | The first answer counts; later ones are refused | `TestApprovalAnsweredTwice`, `TestAnsweredOnTheDashboard` | holds |
| A yes after it expired | Refused | `TestApprovalExpired`, `TestAnExpiredQuestionInTelegram` | holds |
| A yes after the seller changed the price | The question is superseded when the seller writes | `TestApprovalSuperseded`, `TestSellerMessageRacesAYes` | holds |
| A yes days later applies a step that no longer holds (listing sold, rules off, max lowered, scam verdict rose) | `AnswerApproval` checks the held step again (`guard.Recheck`) and refuses it | `TestRecheck`, `TestYesRechecked` | fixed in #132 |
| A yes for another action than the one shown | Telegram shows the stored step, not the model's note, and no Ja for a cut text | `TestAQuestionInTelegram`, `TestNoYesToACutText` | holds, fixed here |
| An MCP key says yes | Approvals are admin routes | `TestMCPToolsOnlyReachTheAccountsOwnRoutes` | holds |
| The user's own words | On the dashboard (`write`), they are sent as written, with no checks, on purpose, so only the user's browser may write them. In Telegram, Zelf antwoorden is an instruction: the AI writes the message, and the guard checks it (#130). Both depend on the chat not being moved (above). | `TestAnswerKinds`, `TestAnswerMyself` | holds; the guard in #130 |

## Other accounts, later

Only admins use the AI buyer now. Before normal accounts do:
- Every session, negotiation and action is keyed by `user_id`, and claims run per account. One account's session must never serve another's action: add a test for it.
- An admin can't read another account's chats today. An admin page that shows them would need its own rows here.
- The caps per account (#83).

## Open decisions

1. **Q1:** does a bid bind? The doc counts it as money until the terms are checked.
2. **Q2:** is one Telegram account enough to say yes above the max?
3. **Q3:** where the app key lives. This covers the scrapers too.
4. **Q5:** what a stolen password or dashboard session may do unseen: whether a change to the max or the mode, a `write` or a Ja on the dashboard is told on Telegram, or asks for the password again.

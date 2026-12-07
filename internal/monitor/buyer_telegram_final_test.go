package monitor

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/store"
)

// The AI buyer in Telegram (#79): the cases the final review found.

// otherAccount is a second admin with a product and a linked chat of its own;
// c asks for it while use runs.
func (c *buyerChat) otherAccount(chat int64) func(use func()) {
	c.t.Helper()
	account, err := c.s.CreateAccount(fmt.Sprintf("ander%d@voorbeeld.nl", chat), "een-lang-wachtwoord-1", i18n.NL)
	if err != nil {
		c.t.Fatal(err)
	}
	buyerAdmin(c.t, c.s, account)
	watch, err := c.s.CreateWatch(c.t.Context(), c.s.Queries, manualTestConfig(), account)
	if err != nil {
		c.t.Fatal(err)
	}
	execSQL(c.t, c.s, `INSERT INTO telegram_chats (user_id, chat_id, first_name, linked_at) VALUES ($1, $2, 'Kim', $3)`, account, chat, c.clock.Add(-time.Hour))
	return func(use func()) {
		admin, ownWatch := c.admin, c.watch
		c.admin, c.watch = account, watch
		defer func() { c.admin, c.watch = admin, ownWatch }()
		use()
	}
}

// An account deleted (deletion keeps its row, with deleted_at): its messages
// turn neutral, without the product, and nothing of them is kept.
func TestADeletedAccountTurnsNeutral(t *testing.T) {
	c := newBuyerChat(t)
	c.ask("m1", time.Hour)
	c.send()
	q := *c.bot.last()
	execSQL(t, c.s, `UPDATE users SET deleted_at = now() WHERE id = $1`, c.admin)
	c.send()
	if got := c.bot.message(q.ID); got.Text != neutralText || len(got.Buttons) != 0 {
		t.Fatalf("after the delete: %+v", got)
	}
	if n := countRows(t, c.s, `SELECT count(*) FROM telegram_buyer_messages`); n != 0 {
		t.Fatalf("%d rows left", n)
	}
}

// Telegram asks to wait while a message must turn neutral: it waits and
// tries again, as often as it takes, and the message is never given up.
func TestANeutralMessageWaitsOutA429(t *testing.T) {
	c := newBuyerChat(t)
	a := c.ask("m1", time.Hour)
	c.send()
	q := *c.bot.last()
	execSQL(t, c.s, `DELETE FROM negotiations WHERE id = $1`, a.NegotiationID)
	for range buyerAttempts + 1 {
		c.bot.mu.Lock()
		c.bot.status["555"] = 429
		c.bot.mu.Unlock()
		c.send()
		*c.clock = c.clock.Add(time.Hour)
	}
	if n := countRows(t, c.s, `SELECT count(*) FROM telegram_buyer_messages`); n != 1 {
		t.Fatalf("%d rows after the waits", n)
	}
	if got := c.bot.message(q.ID); !strings.Contains(got.Text, "PS5") {
		t.Fatalf("changed while Telegram said wait: %+v", got)
	}
	c.bot.mu.Lock()
	delete(c.bot.status, "555")
	c.bot.mu.Unlock()
	c.send()
	if got := c.bot.message(q.ID); got.Text != neutralText {
		t.Fatalf("after the wait: %+v", got)
	}
}

// A chat that links again starts afresh: what the bot showed turns neutral,
// and a new status message only lists what happens after the link.
func TestARelinkStartsAfresh(t *testing.T) {
	c := newBuyerChat(t)
	ctx := t.Context()
	a := c.ask("m1", time.Hour)
	c.send()
	c.bidSent(a)
	c.send()
	status := *c.bot.last()
	if !strings.Contains(status.Text, "Bod "+i18n.Euro(i18n.NL, 27000)) {
		t.Fatalf("the status message: %q", status.Text)
	}
	*c.clock = c.clock.Add(time.Minute)
	code, _, err := c.s.NewTelegramCode(ctx, c.admin, *c.clock)
	if err != nil {
		t.Fatal(err)
	}
	if linked, err := c.s.LinkTelegramChat(ctx, 0, code, c.chat, "Sam", *c.clock); err != nil || !linked.Linked {
		t.Fatalf("link %+v %v", linked, err)
	}
	*c.clock = c.clock.Add(time.Minute)
	before := c.bot.count()
	c.send()
	if got := c.bot.message(status.ID); got.Text != "<b>"+"switch"+"</b>\n"+neutralText && !strings.HasSuffix(got.Text, neutralText) {
		t.Fatalf("the old status message: %q", got.Text)
	}
	if n := c.bot.count(); n != before {
		t.Fatalf("%d new messages about the past", n-before)
	}
	if _, err := c.s.RecordIncoming(ctx, a.NegotiationID, store.Incoming{Kind: buyer.SendBid, AmountCents: 28000, ExternalID: "b-1"}, *c.clock); err != nil {
		t.Fatal(err)
	}
	c.send()
	got := c.bot.last()
	if got.ID == status.ID || !strings.Contains(got.Text, "Tegenbod") || strings.Contains(got.Text, "Bod "+i18n.Euro(i18n.NL, 27000)) {
		t.Fatalf("after the link: %+v", got)
	}
}

// A chat that blocked the bot takes in what happens meanwhile without a
// message: after the unblock, no burst of pushes about that time.
func TestAnUnblockSendsNoBacklog(t *testing.T) {
	c := newBuyerChat(t)
	ctx := t.Context()
	a := c.ask("m1", time.Hour)
	c.bidSent(a)
	c.send()
	before := c.bot.count()
	if err := c.s.BlockTelegramChat(ctx, 0, c.chat, *c.clock); err != nil {
		t.Fatal(err)
	}
	if err := c.s.CancelNegotiation(ctx, c.admin, a.NegotiationID, *c.clock); err != nil {
		t.Fatal(err)
	}
	c.send()
	if err := c.s.UnblockTelegramChat(ctx, 0, c.chat, *c.clock); err != nil {
		t.Fatal(err)
	}
	c.send()
	c.send()
	if n := c.bot.count(); n != before {
		t.Fatalf("%d messages about the time it was blocked: %+v", n-before, c.bot.last())
	}
}

// One chat's backlog doesn't keep another chat's question out of the round.
func TestTwoChatsShareARound(t *testing.T) {
	c := newBuyerChat(t)
	c.s.BuyerLimits.Open = 100
	for i := range buyerRows + 2 {
		c.ask(fmt.Sprintf("m%d", i), time.Hour)
	}
	as := c.otherAccount(777)
	as(func() { c.ask("m999", time.Hour) })
	c.send()
	if sent := c.bot.sentTo("777"); len(sent) != 1 {
		t.Fatalf("the other chat got %d messages in the first round", len(sent))
	}
	if sent := c.bot.sentTo("555"); len(sent) != buyerPerChat {
		t.Fatalf("the busy chat got %d messages", len(sent))
	}
}

// Zelf antwoorden on one question, then on another: a reply to the first
// prompt answers neither.
func TestAReplyToAnOldPrompt(t *testing.T) {
	c := newBuyerChat(t)
	a := c.ask("m1", time.Hour)
	b := c.ask("m2", time.Hour)
	c.send()
	c.press(c.bot.sentTo("555")[0].ID, "q:"+a.ID+":o")
	first := c.bot.last()
	if !first.ForceReply {
		t.Fatalf("no prompt: %+v", first)
	}
	c.press(c.bot.sentTo("555")[1].ID, "q:"+b.ID+":o")
	second := c.bot.last()
	c.next++
	c.poll(textUpdate(c.next, c.chat, "bied 250", first.ID))
	if got := c.bot.last(); !strings.Contains(got.Text, "ander bericht") {
		t.Fatalf("a reply to the old prompt: %+v", got)
	}
	if c.status(a.ID) != "open" || c.status(b.ID) != "open" {
		t.Fatal("a reply to an old prompt answered")
	}
	*c.clock = c.clock.Add(time.Minute)
	c.next++
	c.poll(textUpdate(c.next, c.chat, "bied 250", second.ID))
	if c.status(b.ID) != "answered" || c.status(a.ID) != "open" {
		t.Fatalf("the reply to the current prompt: a %s, b %s", c.status(a.ID), c.status(b.ID))
	}
}

// A send interrupted between Telegram and the database: a question is sent
// again, a notice isn't.
func TestAnInterruptedSend(t *testing.T) {
	c := newBuyerChat(t)
	ctx := t.Context()
	a := c.ask("m1", time.Hour)
	c.bidSent(a)
	c.send()
	execSQL(t, c.s, `UPDATE telegram_buyer_messages SET message_id = NULL, shown = '', sending_at = now() WHERE kind = 'status'`)
	before := c.bot.count()
	if err := c.s.CancelNegotiation(ctx, c.admin, a.NegotiationID, *c.clock); err != nil {
		t.Fatal(err)
	}
	c.send()
	// The status message is sent again; the notice is queued.
	if n := c.bot.count(); n != before+2 {
		t.Fatalf("%d messages", n-before)
	}
	execSQL(t, c.s, `UPDATE telegram_buyer_messages SET message_id = NULL, shown = '', sending_at = now() WHERE kind = 'notice'`)
	before = c.bot.count()
	c.send()
	if n := c.bot.count(); n != before {
		t.Fatalf("an interrupted notice sent again: %+v", c.bot.last())
	}
	if n := countRows(t, c.s, `SELECT count(*) FROM telegram_buyer_messages WHERE kind = 'notice' AND shown = 'unsure'`); n != 1 {
		t.Fatalf("%d notices marked unsure", n)
	}
}

// Telegram counts UTF-16 units: an emoji counts twice.
func TestVisibleLengthCountsUTF16(t *testing.T) {
	if n := visibleLength("<b>a😀</b> &amp;"); n != 5 {
		t.Fatalf("length %d", n)
	}
}

// Ja on a question whose step no longer fits where the negotiation is: the
// toast says so, and nothing is answered.
func TestAYesThatNoLongerFits(t *testing.T) {
	c := newBuyerChat(t)
	ctx := t.Context()
	c.listed("m1", c.rules())
	id, _, err := c.s.StartNegotiation(ctx, store.NewNegotiation{Account: c.admin, WatchID: c.watch, ItemID: "m1", Title: "PS5",
		URL: "https://www.marktplaats.nl/v/m1", AskingCents: ptr(int64(30000)), PriceType: "FIXED", Rules: c.rules()}, *c.clock)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.s.RecordIncoming(ctx, id, store.Incoming{Kind: buyer.SendMessage, Text: "Hallo", ExternalID: "in-m1"}, *c.clock); err != nil {
		t.Fatal(err)
	}
	execSQL(t, c.s, `UPDATE negotiations SET wake_at = $2 WHERE id = $1`, id, *c.clock)
	claim, err := c.s.ClaimNegotiation(ctx, "agent", *c.clock, time.Hour)
	if err != nil || claim.ID != id {
		t.Fatalf("claim %+v %v", claim, err)
	}
	a, err := c.s.Ask(ctx, id, claim.ClaimID, buyer.Question{Kind: buyer.AboutPrice, Note: "akkoord?",
		Step: buyer.Step{To: buyer.Agreed, AgreedCents: 27000, SeenSeq: claim.EventSeq}, ExpiresAt: c.clock.Add(time.Hour)}, *c.clock)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.s.ReleaseNegotiation(ctx, id, claim.ClaimID, nil, *c.clock); err != nil {
		t.Fatal(err)
	}
	c.send()
	execSQL(t, c.s, `UPDATE negotiations SET resume_state = 'found' WHERE id = $1`, id)
	if toast := c.press(c.bot.last().ID, "q:"+a.ID+":y"); toast != "Dat kan nu niet meer. Kijk op het dashboard." {
		t.Fatalf("toast %q", toast)
	}
	if c.status(a.ID) != "open" {
		t.Fatal("answered anyway")
	}
}

// A message Ja would send that is cut short in the question says where the
// whole text is.
func TestACutMessageSaysSo(t *testing.T) {
	long, _ := json.Marshal(buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: strings.Repeat("woord ", 200)}}})
	short, _ := json.Marshal(buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Hoi"}}})
	if _, cut := stepActionCut(i18n.NL, long); !cut {
		t.Fatal("a long message not cut")
	}
	if _, cut := stepActionCut(i18n.NL, short); cut {
		t.Fatal("a short message cut")
	}
	v := db.QuestionViewRow{ID: "0193f6c2-7d1a-7c3e-9b4f-2a6d8e1f0c5b", Title: "PS5", Step: long, ExpiresAt: time.Now().Add(time.Hour)}
	if text := questionHTML(i18n.NL, v, "open", time.Now()); !strings.Contains(text, "Ingekort, dus hier geen Ja: kies Nee of Zelf antwoorden.") {
		t.Fatalf("no word on the cut: %q", text)
	}
}

// /stop for one negotiation says 1, without a formatting error.
func TestStopForOne(t *testing.T) {
	c := newBuyerChat(t)
	c.ask("m1", time.Hour)
	c.next++
	c.poll(textUpdate(c.next, c.chat, "/stop", 0))
	if got := c.bot.last().Text; !strings.HasPrefix(got, "AI-koper gestopt: 1 onderhandeling staat op pauze") || strings.Contains(got, "%!") {
		t.Fatalf("reply %q", got)
	}
}

// Paused and resumed before the Sender's round: the question still shows it
// was paused, not withdrawn.
func TestPausedAndResumedBeforeTheRound(t *testing.T) {
	c := newBuyerChat(t)
	a := c.ask("m1", time.Hour)
	c.send()
	q := *c.bot.last()
	if err := c.s.PauseNegotiation(t.Context(), c.admin, a.NegotiationID, *c.clock); err != nil {
		t.Fatal(err)
	}
	if err := c.s.ResumeNegotiation(t.Context(), c.admin, a.NegotiationID, *c.clock); err != nil {
		t.Fatal(err)
	}
	c.send()
	if got := c.bot.message(q.ID); !strings.Contains(got.Text, "Gepauzeerd") {
		t.Fatalf("after a pause and a resume: %q", got.Text)
	}
}

// rules are the Koopregels ask uses: ask for everything.
func (c *buyerChat) rules() config.BuyRules {
	rules := config.DefaultBuyRules()
	rules.Mode = config.BuyModeAsk
	rules.Price.MaxCents = ptr(int64(26000))
	return rules
}

// Ja on a step that no longer holds (the product was stopped since): the
// toast says so, and nothing goes out (#132).
func TestAYesThatNoLongerHolds(t *testing.T) {
	c := newBuyerChat(t)
	a := c.ask("m7", time.Hour)
	c.send()
	q := *c.bot.last()
	execSQL(t, c.s, `UPDATE watches SET archived_at = now() WHERE id = $1`, c.watch)
	if toast := c.press(q.ID, notify.QuestionData(a.ID, 'y')); toast != i18n.T(i18n.NL, "buyer.tg.toast.no_longer_holds") {
		t.Fatalf("toast %q", toast)
	}
	if n := countRows(t, c.s, `SELECT count(*) FROM buyer_actions WHERE negotiation_id = $1`, a.NegotiationID); n != 0 {
		t.Fatalf("%d actions after a yes that no longer holds", n)
	}
}

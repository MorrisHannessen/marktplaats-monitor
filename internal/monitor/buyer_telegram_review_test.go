package monitor

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/store"
)

// The AI buyer in Telegram (#79): the cases the build review found.

// neutralText is what a message turns into when it must no longer show
// anything of the negotiation.
const neutralText = "Dit bericht is niet meer actueel."

func countRows(t *testing.T, s *store.Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRow(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// bidSent answers a's question yes on the dashboard and sends its bid, as #75
// will: a bid_out event.
func (c *buyerChat) bidSent(a store.Approval) {
	c.t.Helper()
	ctx := c.t.Context()
	if _, err := c.s.AnswerApproval(ctx, store.AnswerInput{ApprovalID: a.ID, Account: c.admin, Answer: buyer.Yes, Via: buyer.Dashboard}, *c.clock); err != nil {
		c.t.Fatal(err)
	}
	action, err := c.s.ClaimAction(ctx, "sender", *c.clock, time.Minute)
	if err != nil {
		c.t.Fatal(err)
	}
	if err := c.s.FinishAction(ctx, action.ID, action.ClaimID, store.ActionResult{Sent: true}, *c.clock); err != nil {
		c.t.Fatal(err)
	}
}

// Every state a step can move to has words, in both languages.
func TestStepTargetsHaveWords(t *testing.T) {
	for _, to := range buyer.States {
		step := buyer.Step{To: to}
		if to == buyer.Agreed {
			step.AgreedCents = 25000
		}
		if step.Validate() != nil {
			continue
		}
		b, _ := json.Marshal(step)
		for _, lang := range []i18n.Lang{i18n.NL, i18n.EN} {
			if got := stepAction(lang, b); strings.Contains(got, "buyer.tg") || got == i18n.T(lang, "buyer.tg.do.nothing") {
				t.Errorf("%s in %s: %q", to, lang, got)
			}
		}
	}
	b, _ := json.Marshal(buyer.Step{Send: []buyer.Send{{Kind: buyer.SendBid, AmountCents: 27000}}, To: buyer.Negotiating})
	if got := stepAction(i18n.NL, b); got != "bieden: <b>€270</b> · verder naar: in onderhandeling" {
		t.Fatalf("%q", got)
	}
}

// A question always fits in one Telegram message, also answered yes with
// every message of its step long.
func TestAQuestionFitsInAMessage(t *testing.T) {
	sends := []buyer.Send{}
	for range buyer.MaxSends {
		sends = append(sends, buyer.Send{Kind: buyer.SendMessage, Text: strings.Repeat("Is hij nog te koop & werkt alles? ", 100)})
	}
	step, _ := json.Marshal(buyer.Step{Send: sends})
	now := time.Now()
	yes, via := "yes", "telegram"
	v := db.QuestionViewRow{ID: "0193f6c2-7d1a-7c3e-9b4f-2a6d8e1f0c5b", Title: strings.Repeat("PS5 <disc> ", 100), AskingCents: ptr(int64(30000)),
		SellerSaid: strings.Repeat("Ja & nee <b>", 200), Step: step, ExpiresAt: now.Add(time.Hour), Answer: &yes, AnsweredVia: &via, ClosedAt: &now}
	for _, state := range []string{"open", "waiting", "expired", "answered:yes:telegram", "paused"} {
		for _, lang := range []i18n.Lang{i18n.NL, i18n.EN} {
			text := questionHTML(lang, v, state, now)
			if n := visibleLength(text); n > notify.MaxMessage {
				t.Errorf("%s in %s: %d characters", state, lang, n)
			}
			if strings.Contains(text, "<disc>") || strings.Contains(text, "Ja & nee") {
				t.Errorf("%s: not escaped", state)
			}
		}
	}
}

// A time on another day says which day.
func TestWhen(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, amsterdam)
	if got := when(i18n.NL, now.Add(2*time.Hour), now); got != "14:00" {
		t.Errorf("today: %q", got)
	}
	if got := when(i18n.NL, now.Add(36*time.Hour), now); got != "20-11 00:00" {
		t.Errorf("another day: %q", got)
	}
	if got := when(i18n.EN, now.Add(36*time.Hour), now); got != "20/11 00:00" {
		t.Errorf("another day in English: %q", got)
	}
}

// Linking tells an account with the buyer what /stop does for it.
func TestLinkedHintForTheBuyer(t *testing.T) {
	linked := store.LinkedChat{Linked: true, Email: "ik@voorbeeld.nl", Language: i18n.NL}
	if got := botLinked(linked, true); !strings.Contains(got, "/ontkoppel") || strings.Contains(got, i18n.T(i18n.NL, "telegram.bot.stop_hint")) {
		t.Fatalf("with the buyer: %q", got)
	}
	if got := botLinked(linked, false); !strings.Contains(got, i18n.T(i18n.NL, "telegram.bot.stop_hint")) {
		t.Fatalf("without: %q", got)
	}
}

// An English account gets English.
func TestAQuestionInEnglish(t *testing.T) {
	c := newBuyerChat(t)
	execSQL(t, c.s, `UPDATE users SET language = 'en' WHERE id = $1`, c.admin)
	a := c.ask("m1", time.Hour)
	c.send()
	q := *c.bot.last()
	if !strings.Contains(q.Text, "<b>Yes</b> = bid <b>€270</b>") || !strings.Contains(q.Text, "Answer before") || q.Buttons[1][0].Text != "Answer myself" {
		t.Fatalf("%+v", q)
	}
	if toast := c.press(q.ID, "q:"+a.ID+":n"); toast != "No" {
		t.Fatalf("toast %q", toast)
	}
}

// A chat linked later gets nothing of what happened before: not the ended
// negotiations, not the history of a running one. What happens next it gets.
func TestANewChatGetsNoHistory(t *testing.T) {
	c := newBuyerChat(t)
	ctx := t.Context()
	running := c.ask("m1", time.Hour)
	c.bidSent(running)
	ended := c.ask("m2", time.Hour)
	if err := c.s.CancelNegotiation(ctx, c.admin, ended.NegotiationID, *c.clock); err != nil {
		t.Fatal(err)
	}
	// Linked now, to another chat, before the sender ever ran.
	*c.clock = c.clock.Add(time.Minute)
	execSQL(t, c.s, `UPDATE telegram_chats SET chat_id = 556, linked_at = $2 WHERE user_id = $1`, c.admin, *c.clock)
	*c.clock = c.clock.Add(time.Minute)
	c.send()
	c.send()
	if n := c.bot.count(); n != 0 {
		t.Fatalf("%d messages about the past: %+v", n, c.bot.last())
	}
	// The seller counters: that is news.
	if _, err := c.s.RecordIncoming(ctx, running.NegotiationID, store.Incoming{Kind: buyer.SendBid, AmountCents: 28000, ExternalID: "b-1"}, *c.clock); err != nil {
		t.Fatal(err)
	}
	c.send()
	sent := c.bot.sentTo("556")
	// Only what happened after the link: not the bid before it.
	if len(sent) != 1 || !strings.Contains(sent[0].Text, "Tegenbod "+i18n.Euro(i18n.NL, 28000)) || strings.Contains(sent[0].Text, "Bod "+i18n.Euro(i18n.NL, 27000)) {
		t.Fatalf("after news: %+v", sent)
	}
}

// A negotiation deleted (forget a seller, retention, a deleted account): its
// messages turn neutral, and nothing of it is kept.
func TestADeletedNegotiationTurnsNeutral(t *testing.T) {
	c := newBuyerChat(t)
	a := c.ask("m1", time.Hour)
	c.send()
	q := *c.bot.last()
	execSQL(t, c.s, `DELETE FROM negotiations WHERE id = $1`, a.NegotiationID)
	c.send()
	if got := c.bot.message(q.ID); got.Text != neutralText || len(got.Buttons) != 0 {
		t.Fatalf("after the delete: %+v", got)
	}
	if n := countRows(t, c.s, `SELECT count(*) FROM telegram_buyer_messages`); n != 0 {
		t.Fatalf("%d rows left", n)
	}
}

// Telegram won't take a closed question's new text: its buttons go anyway,
// and it isn't tried again and again.
func TestAClosedQuestionLosesItsButtons(t *testing.T) {
	c := newBuyerChat(t)
	a := c.ask("m1", time.Hour)
	c.send()
	q := *c.bot.last()
	c.bot.mu.Lock()
	c.bot.editStatus["555"] = 400
	c.bot.mu.Unlock()
	if _, err := c.s.AnswerApproval(t.Context(), store.AnswerInput{ApprovalID: a.ID, Account: c.admin, Answer: buyer.No, Via: buyer.Dashboard}, *c.clock); err != nil {
		t.Fatal(err)
	}
	c.send()
	if got := c.bot.message(q.ID); len(got.Buttons) != 0 {
		t.Fatalf("still buttons: %+v", got)
	}
	c.bot.called()
	c.send()
	if calls := c.bot.called(); slices.Contains(calls, "editMessageText") {
		t.Fatalf("tried again: %v", calls)
	}
}

// A paused question stays paused in its message after a resume.
func TestAPausedQuestionStaysPaused(t *testing.T) {
	c := newBuyerChat(t)
	a := c.ask("m1", time.Hour)
	c.send()
	q := *c.bot.last()
	c.press(q.ID, "q:"+a.ID+":p")
	c.send()
	if err := c.s.ResumeNegotiation(t.Context(), c.admin, a.NegotiationID, *c.clock); err != nil {
		t.Fatal(err)
	}
	c.send()
	if got := c.bot.message(q.ID); !strings.Contains(got.Text, "Gepauzeerd") {
		t.Fatalf("after the resume: %q", got.Text)
	}
}

// One chat gets a few messages a round; the rest comes next round.
func TestOneChatGetsAFewARound(t *testing.T) {
	c := newBuyerChat(t)
	for i := range buyerPerChat + 2 {
		c.ask(fmt.Sprintf("m%d", i), time.Hour)
	}
	c.send()
	if n := c.bot.count(); n != buyerPerChat {
		t.Fatalf("%d messages in the first round", n)
	}
	c.send()
	if n := c.bot.count(); n != buyerPerChat+2 {
		t.Fatalf("%d messages after the second round", n)
	}
}

// A notice Telegram makes wait: the chat waits, and the notice goes later.
func TestANoticeWaits(t *testing.T) {
	c := newBuyerChat(t)
	ctx := t.Context()
	a := c.ask("m1", time.Hour)
	c.bidSent(a)
	c.send()
	before := c.bot.count()
	if err := c.s.CancelNegotiation(ctx, c.admin, a.NegotiationID, *c.clock); err != nil {
		t.Fatal(err)
	}
	c.bot.mu.Lock()
	c.bot.sendStatus["555"] = 429
	c.bot.mu.Unlock()
	c.send()
	var retry *time.Time
	if err := c.s.DB.QueryRow(ctx, `SELECT retry_at FROM telegram_chats WHERE chat_id = 555`).Scan(&retry); err != nil || retry == nil {
		t.Fatalf("no wait after a 429: %v", err)
	}
	c.bot.mu.Lock()
	delete(c.bot.sendStatus, "555")
	c.bot.mu.Unlock()
	execSQL(t, c.s, `UPDATE telegram_chats SET retry_at = NULL`)
	c.send()
	c.send()
	if c.bot.count() != before+1 || !strings.Contains(c.bot.last().Text, "Geannuleerd") {
		t.Fatalf("the notice: %d %+v", c.bot.count()-before, c.bot.last())
	}
}
